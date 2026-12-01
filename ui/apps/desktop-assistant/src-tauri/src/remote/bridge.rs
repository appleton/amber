use super::client::Socket;
use crate::helper::HelperJsonRpcError as Error;
use futures_util::{SinkExt, StreamExt};
use serde_json::{json, Value};
use std::{
    collections::{HashMap, VecDeque},
    time::Duration,
};
use tauri::{ipc::Channel, Emitter, WebviewWindow};
use tokio::{
    sync::{mpsc, oneshot},
    time::{sleep_until, timeout, Instant},
};
use tokio_tungstenite::tungstenite::Message;
use uuid::Uuid;

type Reply = oneshot::Sender<Result<Value, Error>>;
pub enum Command {
    Bind(Channel<Value>, oneshot::Sender<()>),
    Request(String, Value, Option<Reply>),
    Ack(u64, usize),
}
pub struct Bridge {
    pub endpoint: String,
    pub capability: Value,
    pub sender: mpsc::Sender<Command>,
    actor: tauri::async_runtime::JoinHandle<()>,
}
impl Bridge {
    pub fn start(window: WebviewWindow, name: String, ws: Socket, capability: Value) -> Self {
        let (sender, rx) = mpsc::channel(128);
        let endpoint = Uuid::new_v4().to_string();
        let actor = tauri::async_runtime::spawn(run(window, name, endpoint.clone(), ws, rx));
        Self {
            endpoint,
            capability,
            sender,
            actor,
        }
    }
    pub fn descriptor(&self) -> Value {
        json!({"endpoint":self.endpoint,"capability":self.capability})
    }
}
impl Drop for Bridge {
    fn drop(&mut self) {
        self.actor.abort();
    }
}

pub async fn call(
    sender: mpsc::Sender<Command>,
    method: String,
    params: Value,
    notify: bool,
) -> Result<Value, Error> {
    let (tx, rx) = oneshot::channel();
    sender
        .try_send(Command::Request(method, params, (!notify).then_some(tx)))
        .map_err(|_| Error::transport("Remote window disconnected or busy"))?;
    if notify {
        return Ok(Value::Null);
    }
    rx.await
        .map_err(|_| Error::transport("Remote connection lost; request outcome unknown"))?
}

// Dispatch inbound calls and replies even while awaiting application of a batch:
// a webview notification can make a reentrant helper request.
async fn run(
    window: WebviewWindow,
    name: String,
    endpoint: String,
    mut ws: Socket,
    mut commands: mpsc::Receiver<Command>,
) {
    let mut target: Option<Channel<Value>> = None;
    let mut next_id = 0u64;
    let mut replies = HashMap::<u64, Reply>::new();
    let mut notifications = VecDeque::<Value>::new();
    let mut pending_ack = None;
    let mut deadline = Instant::now();
    // The daemon pings every 30s. A sleeping laptop can keep a half-open TCP
    // connection after waking on a different network.
    let mut last_frame = Instant::now();
    let mut sequence = 0u64;
    loop {
        if let Some(channel) = target.as_ref() {
            if pending_ack.is_none() {
                if let Some(value) = notifications.pop_front() {
                    sequence += 1;
                    if channel
                        .send(json!({"id":sequence,"notifications":[value]}))
                        .is_err()
                    {
                        break;
                    }
                    pending_ack = Some(sequence);
                    deadline = Instant::now() + Duration::from_secs(12);
                }
            }
        }
        let outgoing = tokio::select! {
            _ = sleep_until(deadline), if pending_ack.is_some() => break,
            _ = sleep_until(last_frame + Duration::from_secs(90)) => break,
            cmd = commands.recv() => match cmd {
                None => break,
                Some(Command::Bind(channel, ready)) => {
                    if target.is_none() {
                        target = Some(channel);
                        let _ = ready.send(());
                    }
                    None
                }
                Some(Command::Ack(id, applied)) => {
                    if pending_ack == Some(id) {
                        if applied != 1 { break }
                        pending_ack = None;
                    }
                    None
                }
                Some(Command::Request(method, params, reply)) => {
                    let mut request = json!({"jsonrpc":"2.0","method":method,"params":params});
                    if let Some(tx) = reply {
                        if replies.len() >= 1024 {
                            let _ = tx.send(Err(Error::transport("Too many pending remote requests")));
                            continue;
                        }
                        next_id += 1;
                        request["id"] = json!(next_id);
                        replies.insert(next_id, tx);
                    }
                    Some(Message::text(request.to_string()))
                }
            },
            frame = ws.next() => {
                last_frame = Instant::now();
                match frame {
                    Some(Ok(Message::Text(frame))) => {
                        let Ok(msg) = serde_json::from_str::<Value>(&frame) else { break };
                        if msg["method"].is_string() && !msg["id"].is_null() {
                            let error = json!({"jsonrpc":"2.0","id":msg["id"],"error":{"code":-32601,"message":"Method not found"}});
                            Some(Message::text(error.to_string()))
                        } else if msg["method"].is_string() {
                            if notifications.len() >= 256 { break }
                            notifications.push_back(msg);
                            None
                        } else {
                            if let Some(tx) = msg["id"].as_u64().and_then(|id| replies.remove(&id)) {
                                let result = match msg.get("error") {
                                    Some(e) => Err(Error::from_jsonrpc(e)),
                                    None => Ok(msg["result"].clone()),
                                };
                                let _ = tx.send(result);
                            }
                            None
                        }
                    }
                    Some(Ok(Message::Ping(bytes))) => Some(Message::Pong(bytes)),
                    Some(Ok(Message::Pong(_))) => None,
                    _ => break,
                }
            }
        };
        if let Some(frame) = outgoing {
            if !matches!(
                timeout(Duration::from_secs(15), ws.send(frame)).await,
                Ok(Ok(()))
            ) {
                break;
            }
        }
    }
    let _ = window.set_title(&format!("Camber — {name} (disconnected)"));
    let _ = window.emit_to(window.label(), "camber:remote-connection-closed", endpoint);
    if let Some(channel) = target {
        let _ = channel.send(json!({"closed":true}));
    }
}
