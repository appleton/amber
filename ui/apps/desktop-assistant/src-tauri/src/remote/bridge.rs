use super::client::Socket;
use crate::helper::HelperJsonRpcError as Error;
use futures_util::{SinkExt, StreamExt};
use serde_json::{json, Value};
use std::{
    collections::{HashMap, VecDeque},
    time::Duration,
};
use tauri::{ipc::Channel, Emitter, Webview};
use tokio::{
    sync::{mpsc, oneshot},
    time::{sleep_until, timeout, Instant},
};
use tokio_tungstenite::tungstenite::Message;
use uuid::Uuid;

type Reply = oneshot::Sender<Result<Value, Error>>;
pub enum Command {
    Namespace(bool),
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
    pub fn start(window: Webview, ws: Socket, capability: Value) -> Self {
        let (sender, rx) = mpsc::channel(128);
        let _ = sender.try_send(Command::Namespace(capability["rpcNamespace"] != "amber"));
        let endpoint = Uuid::new_v4().to_string();
        let closed_endpoint = endpoint.clone();
        let actor = tauri::async_runtime::spawn(async move {
            let channel = run(ws, rx, Duration::from_secs(12), false).await;
            let _ = window.emit_to(
                window.label(),
                "amber:remote-connection-closed",
                closed_endpoint,
            );
            if let Some(channel) = channel {
                let _ = channel.send(json!({"closed":true}));
            }
        });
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
        .map_err(|_| Error::transport("Remote connection disconnected or busy"))?;
    if notify {
        return Ok(Value::Null);
    }
    rx.await
        .map_err(|_| Error::transport("Remote connection lost; request outcome unknown"))?
}

// The helper owns the idle deadline for each paired didAppend request. Keep
// only reply routing data while the webview reads and applies the batch.
struct ConversationAck {
    request_id: Value,
    applied_seq: Value,
    subscription_id: Value,
}

impl ConversationAck {
    fn for_request(request: &Value) -> Option<Self> {
        let id = &request["id"];
        if !id.is_u64() && !id.as_str().is_some_and(|s| s.len() <= 256) {
            return None;
        }
        let subscription = request["params"]["subscriptionId"].as_str()?;
        if subscription.len() > 256 {
            return None;
        }
        let seq = request["params"]["events"].as_array()?.last()?["seq"].as_u64()?;
        Some(Self {
            request_id: id.clone(),
            applied_seq: json!(seq),
            subscription_id: json!(subscription),
        })
    }

    fn reply(self, applied: usize) -> Message {
        let reply = if applied == 1 {
            // host.ts checked the actual applied cursor before returning one applied message.
            json!({"jsonrpc":"2.0","id":self.request_id,"result":{"appliedSeq":self.applied_seq}})
        } else {
            json!({"jsonrpc":"2.0","id":self.request_id,"error":{"code":-32603,"message":"Conversation batch was not applied"}})
        };
        Message::text(reply.to_string())
    }
}

fn scoped_resync(message: &Value) -> bool {
    message["method"] == "amber/primary/resync" && message["params"]["subscriptionId"].is_string()
}

// Dispatch inbound calls and replies even while awaiting application of a batch:
// a webview notification can make a reentrant helper request.
pub(super) async fn run(
    mut ws: Socket,
    mut commands: mpsc::Receiver<Command>,
    notification_timeout: Duration,
    background: bool,
) -> Option<Channel<Value>> {
    let mut target: Option<Channel<Value>> = None;
    let mut next_id = 0u64;
    let mut legacy_protocol = false;
    let mut replies = HashMap::<u64, (Reply, Option<Value>)>::new();
    let mut notifications = VecDeque::<(Value, usize)>::new();
    let mut conversations = HashMap::<u64, ConversationAck>::new();
    let mut pending_ack = None;
    let mut deadline = Instant::now();
    // The daemon pings every 30s. A sleeping laptop can keep a half-open TCP
    // connection after waking on a different network.
    let mut last_frame = Instant::now();
    let mut sequence = 0u64;
    let mut last_request = Instant::now();
    loop {
        // An ordinary notification can wait for its own acknowledgement while
        // the webview applies a conversation batch on a separate delivery lane.
        let deliver = target.as_ref().and_then(|_| {
            if pending_ack.is_none() {
                (!notifications.is_empty()).then_some(0)
            } else {
                notifications
                    .iter()
                    .take_while(|(msg, _)| !scoped_resync(msg))
                    .position(|(msg, _)| !msg["id"].is_null())
            }
        });
        let outgoing = tokio::select! {
            _ = std::future::ready(()), if deliver.is_some() => {
                let channel = target.as_ref().unwrap();
                let index = deliver.unwrap();
                sequence += 1;
                if !notifications[index].0["id"].is_null() {
                    let (msg,_) = notifications.remove(index).unwrap();
                    let Some(ack) = ConversationAck::for_request(&msg) else { break };
                    // Match the helper's per-socket admission bound.
                    if conversations.len() >= 64 {
                        Some(ack.reply(0))
                    } else {
                        if channel.send(json!({"id":sequence,"notifications":[msg]})).is_err() { break }
                        conversations.insert(sequence, ack);
                        None
                    }
                } else {
                    // Keep a subscription reset separate from ordinary notifications.
                    let count = if scoped_resync(&notifications[0].0) {
                        conversations.retain(|_, ack| ack.subscription_id != notifications[0].0["params"]["subscriptionId"]);
                        1
                    } else {
                        notifications.iter().take(16)
                            .take_while(|(m,_)| m["id"].is_null() && !scoped_resync(m)).count()
                    };
                    let batch: Vec<_> = notifications.drain(..count).collect();
                    let messages: Vec<_> = batch.iter().map(|(msg,_)|msg).collect();
                    if channel.send(json!({"id":sequence,"notifications":messages})).is_err() { break }
                    pending_ack = Some((sequence, batch));
                    deadline = Instant::now() + notification_timeout;
                    None
                }
            }
            _ = sleep_until(deadline), if pending_ack.is_some() => break,
            _ = sleep_until(last_frame + Duration::from_secs(90)) => break,
            // Keep a transfer socket warm between chunks. A peer that acknowledges
            // pings but never answers a request must also release its SSH lease.
            _ = sleep_until(last_request + Duration::from_secs(if replies.is_empty() { 60 } else { 210 })), if background => break,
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
                    if let Some(ack) = conversations.remove(&id) {
                        Some(ack.reply(applied))
                    } else if pending_ack.as_ref().is_some_and(|(pending, _)| *pending == id) {
                        let (_, batch) = pending_ack.take().unwrap();
                        if !ack_batch(batch, applied, &mut notifications) { break }
                        None
                    } else { None }
                }
                Some(Command::Namespace(legacy)) => { legacy_protocol = legacy; None }
                Some(Command::Request(method, params, reply)) => {
                    last_request = Instant::now();
                    if method.starts_with("camber/") { legacy_protocol = true; }
                    let method = crate::identity::method(&method);
                    let mut request = json!({"jsonrpc":"2.0","method":method,"params":params});
                    crate::identity::protocol(&mut request, legacy_protocol);
                    if let Some(tx) = reply {
                        if replies.len() >= 1024 {
                            let _ = tx.send(Err(Error::transport("Too many pending remote requests")));
                            continue;
                        }
                        next_id += 1;
                        request["id"] = json!(next_id);
                        let stopped = (method == "amber/conversation/unsubscribe").then(||params["subscriptionId"].clone());
                        replies.insert(next_id, (tx, stopped));
                    }
                    Some(Message::text(request.to_string()))
                }
            },
            frame = ws.next(), if notifications.len() < 256 && notifications.iter().map(|(_,size)|size).sum::<usize>() < 4 << 20 => {
                last_frame = Instant::now();
                match frame {
                    Some(Ok(Message::Text(frame))) => {
                        let Ok(mut msg) = serde_json::from_str::<Value>(&frame) else { break };
                        if msg["method"].as_str().is_some_and(|m| m.starts_with("camber/")) { legacy_protocol = true; }
                        crate::identity::protocol(&mut msg, false);
                        if msg["method"].is_string() && !msg["id"].is_null() && (background || msg["method"] != "amber/conversation/didAppend") {
                            let error = json!({"jsonrpc":"2.0","id":msg["id"],"error":{"code":-32601,"message":"Method not found"}});
                            Some(Message::text(error.to_string()))
                        } else if msg["method"].is_string() {
                            if !background {
                                notifications.push_back((msg, frame.len()));
                            }
                            None
                        } else {
                            if let Some((tx, stopped)) = msg["id"].as_u64().and_then(|id| replies.remove(&id)) {
                                // Writes for a stopped stream precede its unsubscribe reply.
                                if let Some(subscription_id) = stopped.filter(|_|msg.get("error").is_none()) {
                                    conversations.retain(|_, ack| ack.subscription_id != subscription_id);
                                    notifications.retain(|(m,_)| m["id"].is_null() || m["params"]["subscriptionId"] != subscription_id);
                                }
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
    target
}

// Conversation rows are durable and must resume from their applied cursor if
// the receiver failed. Other failed notifications must not block the suffix.
fn ack_batch(
    batch: Vec<(Value, usize)>,
    applied: usize,
    queue: &mut VecDeque<(Value, usize)>,
) -> bool {
    if applied > batch.len() {
        return false;
    }
    if let Some((failed, _)) = batch.get(applied) {
        if matches!(
            failed["method"].as_str(),
            Some("amber/conversation/didAppend" | "amber/primary/resync")
        ) {
            return false;
        }
        for entry in batch.into_iter().skip(applied + 1).rev() {
            queue.push_front(entry);
        }
    }
    true
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn backlog_survives_a_late_channel_bind() {
        use tokio::net::{TcpListener, TcpStream};
        use tokio_tungstenite::{tungstenite::protocol::Role, MaybeTlsStream, WebSocketStream};
        let listener = TcpListener::bind(("127.0.0.1", 0)).await.unwrap();
        let client = TcpStream::connect(listener.local_addr().unwrap())
            .await
            .unwrap();
        let (peer, _) = listener.accept().await.unwrap();
        let ws =
            WebSocketStream::from_raw_socket(MaybeTlsStream::Plain(client), Role::Client, None)
                .await;
        let mut daemon = WebSocketStream::from_raw_socket(peer, Role::Server, None).await;
        let (tx, rx) = mpsc::channel(1);
        let actor = tokio::spawn(run(ws, rx, Duration::from_secs(2), false));
        for seq in 0..600 {
            daemon
                .send(Message::text(
                    json!({"method": "fixture/event", "seq": seq}).to_string(),
                ))
                .await
                .unwrap();
        }
        let (delivered, mut received) = mpsc::unbounded_channel();
        let channel = Channel::new(move |body| {
            delivered
                .send(body.deserialize::<Value>().unwrap())
                .unwrap();
            Ok(())
        });
        let (bound, ready) = oneshot::channel();
        tx.send(Command::Bind(channel, bound)).await.unwrap();
        ready.await.unwrap();
        let mut seen = 0;
        while seen < 600 {
            let batch = timeout(Duration::from_secs(2), received.recv())
                .await
                .unwrap()
                .unwrap();
            let entries = batch["notifications"].as_array().unwrap();
            for entry in entries {
                assert_eq!(entry["seq"], seen);
                seen += 1;
            }
            tx.send(Command::Ack(batch["id"].as_u64().unwrap(), entries.len()))
                .await
                .unwrap();
        }
        daemon.send(Message::text(json!({"jsonrpc":"2.0","id":7,"method":"amber/conversation/didAppend","params":{"subscriptionId":"s","events":[{"seq":601},{"seq":602}]}}).to_string())).await.unwrap();
        let batch = received.recv().await.unwrap();
        assert_eq!(batch["notifications"][0]["params"]["events"][1]["seq"], 602);
        assert!(timeout(Duration::from_millis(10), daemon.next())
            .await
            .is_err());
        // One subscription is still hydrating when another receives a batch.
        daemon.send(Message::text(json!({"jsonrpc":"2.0","id":"other","method":"amber/conversation/didAppend","params":{"subscriptionId":"other","events":[{"seq":1}]}}).to_string())).await.unwrap();
        let other = timeout(Duration::from_secs(1), received.recv())
            .await
            .unwrap()
            .unwrap();
        tx.send(Command::Ack(other["id"].as_u64().unwrap(), 0))
            .await
            .unwrap();
        let rejected = daemon.next().await.unwrap().unwrap().into_text().unwrap();
        let rejected: Value = serde_json::from_str(&rejected).unwrap();
        assert_eq!(rejected["id"], "other");
        assert!(rejected["error"].is_object());
        // The helper retires a stalled subscription and reuses the subscription
        // ID. A late webview acknowledgement must not answer its replacement.
        let replacement = |id| {
            Message::text(
                json!({
                    "jsonrpc":"2.0", "id":id, "method":"amber/conversation/didAppend",
                    "params":{"subscriptionId":"other","events":[{"seq":2}]}
                })
                .to_string(),
            )
        };
        // Keep one plain notification in flight and another queued. The request
        // must reach the webview without either plain acknowledgement.
        daemon
            .send(Message::text(r#"{"method":"fixture/first"}"#))
            .await
            .unwrap();
        let plain = received.recv().await.unwrap();
        daemon
            .send(Message::text(r#"{"method":"fixture/second"}"#))
            .await
            .unwrap();
        daemon.send(replacement("retired")).await.unwrap();
        let retired = timeout(Duration::from_secs(1), received.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(retired["notifications"][0]["id"], "retired");
        tx.send(Command::Ack(plain["id"].as_u64().unwrap(), 1))
            .await
            .unwrap();
        let second = received.recv().await.unwrap();
        tx.send(Command::Ack(second["id"].as_u64().unwrap(), 1))
            .await
            .unwrap();
        daemon
            .send(Message::text(
                json!({"method":"amber/primary/resync","params":{"subscriptionId":"other"}})
                    .to_string(),
            ))
            .await
            .unwrap();
        let reset = received.recv().await.unwrap();
        daemon.send(replacement("replacement")).await.unwrap();
        let next = received.recv().await.unwrap();
        for (delivery, applied) in [(retired, 1), (reset, 1), (next, 1)] {
            tx.send(Command::Ack(delivery["id"].as_u64().unwrap(), applied))
                .await
                .unwrap();
        }
        let reply = daemon.next().await.unwrap().unwrap().into_text().unwrap();
        assert_eq!(
            serde_json::from_str::<Value>(&reply).unwrap(),
            json!({"jsonrpc":"2.0","id":"replacement","result":{"appliedSeq":2}})
        );

        tx.send(Command::Ack(batch["id"].as_u64().unwrap(), 1))
            .await
            .unwrap();
        let reply = daemon.next().await.unwrap().unwrap().into_text().unwrap();
        assert_eq!(
            serde_json::from_str::<Value>(&reply).unwrap(),
            json!({"jsonrpc":"2.0","id":7,"result":{"appliedSeq":602}})
        );
        daemon.send(replacement("stopping")).await.unwrap();
        let stopping = received.recv().await.unwrap();
        let (done, stopped) = oneshot::channel();
        tx.send(Command::Request(
            "amber/conversation/unsubscribe".into(),
            json!({"subscriptionId":"other"}),
            Some(done),
        ))
        .await
        .unwrap();
        let stop: Value =
            serde_json::from_str(daemon.next().await.unwrap().unwrap().to_text().unwrap()).unwrap();
        daemon
            .send(Message::text(
                json!({"id":stop["id"],"result":{}}).to_string(),
            ))
            .await
            .unwrap();
        stopped.await.unwrap().unwrap();
        tx.send(Command::Ack(stopping["id"].as_u64().unwrap(), 1))
            .await
            .unwrap();
        // A later ordinary request acts as a barrier for the retired ack.
        tx.send(Command::Request(
            "fixture/barrier".into(),
            Value::Null,
            None,
        ))
        .await
        .unwrap();
        let next: Value =
            serde_json::from_str(daemon.next().await.unwrap().unwrap().to_text().unwrap()).unwrap();
        assert_eq!(next["method"], "fixture/barrier");
        drop(tx);
        actor.await.unwrap();
    }

    #[tokio::test]
    async fn background_list_completes_without_a_window_to_acknowledge_notifications() {
        use tokio::net::{TcpListener, TcpStream};
        use tokio_tungstenite::{tungstenite::protocol::Role, MaybeTlsStream, WebSocketStream};

        let listener = TcpListener::bind(("127.0.0.1", 0)).await.unwrap();
        let client = TcpStream::connect(listener.local_addr().unwrap())
            .await
            .unwrap();
        let (peer, _) = listener.accept().await.unwrap();
        let ws =
            WebSocketStream::from_raw_socket(MaybeTlsStream::Plain(client), Role::Client, None)
                .await;
        let mut daemon = WebSocketStream::from_raw_socket(peer, Role::Server, None).await;
        let (sender, requests) = mpsc::channel(1);
        let worker = tokio::spawn(run(ws, requests, Duration::from_secs(12), true));
        let call = tokio::spawn(call(sender, "amber/acpNav/list".into(), json!({}), false));
        let frame = daemon.next().await.unwrap().unwrap();
        let request: Value = serde_json::from_str(frame.to_text().unwrap()).unwrap();
        assert_eq!(request["method"], "amber/acpNav/list");
        // Exceed the unbound interactive window's notification backlog.
        for _ in 0..300 {
            daemon
                .send(Message::text(r#"{"method":"fixture/change"}"#))
                .await
                .unwrap();
        }
        let result = json!({"projects": [{"path":"/remote/test"}]});
        daemon
            .send(Message::text(
                json!({"id":request["id"], "result":result}).to_string(),
            ))
            .await
            .unwrap();
        assert_eq!(
            timeout(Duration::from_secs(3), call)
                .await
                .unwrap()
                .unwrap()
                .unwrap(),
            result
        );
        worker.await.unwrap();
    }

    #[test]
    fn partial_ack_keeps_untouched_suffix_in_order_and_fences_durable_failures() {
        let mut queue = VecDeque::from([(json!(5), 1)]);
        assert!(ack_batch(
            vec![
                (json!(1), 1),
                (json!({"method":"amber/example"}), 1),
                (json!(3), 1),
                (json!(4), 1)
            ],
            1,
            &mut queue
        ));
        assert_eq!(
            queue,
            VecDeque::from([(json!(3), 1), (json!(4), 1), (json!(5), 1)])
        );
        assert!(!ack_batch(
            vec![(json!({"method":"amber/conversation/didAppend"}), 1)],
            0,
            &mut queue
        ));
        assert!(!ack_batch(
            vec![(
                json!({"method":"amber/primary/resync","params":{"subscriptionId":"retired"}}),
                1
            )],
            0,
            &mut queue
        ));
        assert!(!ack_batch(Vec::new(), 1, &mut queue));
    }
}
