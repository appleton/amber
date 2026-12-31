use super::{bridge, client, project};
use crate::helper::{send_helper_request, HelperJsonRpcError as Error};
use futures_util::{
    stream::{SplitSink, SplitStream},
    SinkExt, StreamExt,
};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    future::Future,
    sync::{
        atomic::{AtomicBool, Ordering},
        Mutex,
    },
    time::Duration,
};
use tauri::{ipc::Channel, AppHandle, Manager, Webview};
use tokio::{
    sync::{mpsc, watch, Mutex as AsyncMutex},
    time::{sleep_until, timeout, Instant},
};
use tokio_tungstenite::tungstenite::Message;
use uuid::Uuid;

const PREPARE_SOURCE: &str = "amber/acpNav/prepareGitSource";
pub(super) const PREPARE_DESTINATION: &str = "amber/acpNav/prepareGitDestination";
const PREPARE_TIMEOUT: Duration = Duration::from_secs(90);
const IDLE_TIMEOUT: Duration = Duration::from_secs(5 * 60);
const WRITE_TIMEOUT: Duration = Duration::from_secs(30);

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Stream {
    stream_token: String,
    local_port: u16,
    #[serde(default)]
    supports_checkout_path: bool,
    #[serde(default)]
    supports_require_existing: bool,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Source {
    #[serde(flatten)]
    stream: Stream,
    project_id: String,
    project_name: String,
    commit: String,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
enum Stage {
    Check,
    Transfer,
    Create,
    Setup,
}

#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub struct TransferProgress {
    stage: Stage,
    output: String,
}

type Report<'a> = &'a (dyn Fn(TransferProgress) + Sync);

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TransferResult {
    workspace_path: String,
    workspace_id: String,
}

pub(crate) fn is_prepare_method(method: &str) -> bool {
    matches!(method, PREPARE_SOURCE | PREPARE_DESTINATION)
}

#[derive(Default)]
pub(crate) struct ActiveTransfers(Mutex<HashMap<String, watch::Sender<()>>>);

impl ActiveTransfers {
    async fn run(
        &self,
        id: &str,
        transfer: impl Future<Output = Result<TransferResult, Error>>,
    ) -> Result<Option<TransferResult>, Error> {
        let (stop, mut cancelled) = watch::channel(());
        {
            let mut active = self.0.lock().unwrap();
            if active.contains_key(id) {
                return Err(Error::transport(
                    "This workspace transfer is already running.",
                ));
            }
            active.insert(id.to_owned(), stop);
        }
        // Dropping the relay closes both sockets. The helpers monitor them
        // even after Git EOF, while checking out the workspace or running setup.
        let result = tokio::select! {
            biased;
            result = transfer => result.map(Some),
            _ = cancelled.changed() => Ok(None),
        };
        self.0.lock().unwrap().remove(id);
        result
    }

    fn cancel(&self, id: &str) {
        if let Some(stop) = self.0.lock().unwrap().get(id) {
            let _ = stop.send(());
        }
    }
}

#[tauri::command]
pub(crate) fn cancel_git_workspace_transfer(
    window: Webview,
    transfers: tauri::State<'_, ActiveTransfers>,
    request_id: String,
) -> Result<(), Error> {
    if window.label() != "main" {
        return Err(Error::transport(
            "Git workspace transfer requires the local main window",
        ));
    }
    transfers.cancel(&request_id);
    Ok(())
}

#[tauri::command]
pub(crate) async fn transfer_git_workspace(
    window: Webview,
    transfers: tauri::State<'_, ActiveTransfers>,
    source_host_id: String,
    destination_host_id: String,
    source_workspace_id: String,
    destination_project_id: Option<String>,
    checkout_path: Option<String>,
    expected_commit: Option<String>,
    request_id: String,
    on_progress: Channel<TransferProgress>,
) -> Result<Option<TransferResult>, Error> {
    if window.label() != "main" {
        return Err(Error::transport(
            "Git workspace transfer requires the local main window",
        ));
    }
    let transfer = async {
        // First event acknowledges registration so an early Cancel cannot be lost.
        let report = |event| {
            let _ = on_progress.send(event);
        };
        report(TransferProgress {
            stage: Stage::Check,
            output: "Connecting to the destination helper…\n".into(),
        });
        let app = window.app_handle();
        let ((source, source_rpc), (destination, destination_rpc)) = tokio::try_join!(
            Host::connect(app, &source_host_id),
            Host::connect(app, &destination_host_id),
        )?;

        let mut params = json!({"workspaceId": source_workspace_id, "requestId": request_id});
        if let Some(commit) = expected_commit {
            params["expectedCommit"] = json!(commit);
        }
        let source_info: Source = source
            .prepare(app, source_rpc, Peer::Source, PREPARE_SOURCE, params)
            .await?;
        report(TransferProgress {
            stage: Stage::Check,
            output: format!(
                "Source commit {:.12}\nPreparing destination…\n",
                source_info.commit
            ),
        });
        let require_existing = destination_project_id.is_some();
        let destination_stream: Stream = destination
            .prepare(
                app,
                destination_rpc,
                Peer::Destination,
                PREPARE_DESTINATION,
                json!({
                    "requestId": request_id,
                    "requireExisting": require_existing,
                    "projectId": destination_project_id.unwrap_or(source_info.project_id),
                    "projectName": source_info.project_name,
                    "checkoutPath": checkout_path,
                    "reportProgress": true,
                    "commit": source_info.commit,
                }),
            )
            .await?;

        if require_existing && !destination_stream.supports_require_existing {
            return Err(Error::transport(
                "Update the destination helper to transfer into a linked checkout safely.",
            ));
        }
        if checkout_path.is_some() && !destination_stream.supports_checkout_path {
            return Err(Error::transport(
                "Update Amber or the helper on the destination host to choose where projects are saved.",
            ));
        }
        let (source_socket, destination_socket) = tokio::try_join!(
            source.stream(app, Peer::Source, &source_info.stream),
            destination.stream(app, Peer::Destination, &destination_stream),
        )?;
        // Keep both host sessions (including their SSH leases) alive for the relay.
        report(TransferProgress {
            stage: Stage::Transfer,
            output: format!("Negotiating Git objects for {:.12}…\n", source_info.commit),
        });
        let result = relay(
            source_socket,
            destination_socket,
            [
                &source_info.stream.stream_token,
                &destination_stream.stream_token,
            ],
            &report,
        )
        .await;
        drop((source, destination));
        result
    };
    transfers.run(&request_id, transfer).await
}

enum Host {
    Local,
    Remote(project::Session),
}

impl Host {
    async fn connect(
        app: &AppHandle,
        host_id: &str,
    ) -> Result<(Self, Option<client::Socket>), Error> {
        if host_id == "local" {
            return Ok((Self::Local, None));
        }
        let id =
            Uuid::parse_str(host_id).map_err(|_| Error::transport("Invalid remote host ID"))?;
        let (session, rpc) = project::Session::for_transfer(app, id).await?;
        Ok((Self::Remote(session), Some(rpc)))
    }

    async fn prepare<T: serde::de::DeserializeOwned>(
        &self,
        app: &AppHandle,
        rpc: Option<client::Socket>,
        peer: Peer,
        method: &str,
        params: Value,
    ) -> Result<T, Error> {
        if let Self::Remote(session) = self {
            session.verify_current(app).await?;
        }
        let result = timeout(PREPARE_TIMEOUT, async {
            if let Some(socket) = rpc {
                let params = project::with_branch_prefix(app, method, params).await?;
                prepare_remote(
                    socket,
                    method,
                    params,
                    matches!(self, Self::Remote(session) if session.legacy_rpc),
                )
                .await
            } else {
                send_helper_request(app, method, params).await
            }
        })
        .await
        .map_err(|_| peer.error("preparation timed out. Retry the transfer."))?
        .map_err(|err| peer.prepare_error(err))?;
        serde_json::from_value(result)
            .map_err(|_| peer.error("returned invalid Git transfer details"))
    }

    async fn stream(
        &self,
        app: &AppHandle,
        peer: Peer,
        stream: &Stream,
    ) -> Result<client::GitConnection, Error> {
        if stream.stream_token.is_empty() {
            return Err(peer.error("omitted the Git stream token"));
        }
        match self {
            Self::Local => client::connect_local_git(stream.local_port, &stream.stream_token)
                .await
                .map(Into::into)
                .map_err(|message| peer.error(message)),
            Self::Remote(session) => session
                .connect_git(app, &stream.stream_token)
                .await
                .map_err(|error| peer.error(error.to_string())),
        }
    }
}

async fn prepare_remote(
    socket: client::Socket,
    method: &str,
    params: Value,
    legacy: bool,
) -> Result<Value, Error> {
    let (sender, commands) = mpsc::channel(2);
    let _ = sender.try_send(bridge::Command::Namespace(legacy));
    let (_, result) = tokio::join!(
        bridge::run(socket, commands, Duration::from_secs(12), true),
        bridge::call(sender, method.to_owned(), params, false),
    );
    result
}

#[derive(Clone, Copy)]
enum Peer {
    Source,
    Destination,
}

impl Peer {
    fn error(self, message: impl AsRef<str>) -> Error {
        let name = match self {
            Self::Source => "Source",
            Self::Destination => "Destination",
        };
        Error::transport(format!("{name} Git transfer: {}", message.as_ref()))
    }

    fn prepare_error(self, error: Error) -> Error {
        if error.to_jsonrpc_value()["code"] == -32601 {
            self.error("helper does not support Git workspace transfer. Update Amber or the helper on that host, then retry.")
        } else {
            error
        }
    }

    fn status(self, text: &str, secrets: [&str; 2]) -> Result<Option<TransferResult>, Error> {
        let status: Value =
            serde_json::from_str(text).map_err(|_| self.error("invalid completion status"))?;
        match (status.get("result"), status.get("error")) {
            (None, Some(Value::String(message))) => {
                let mut message = message.clone();
                for secret in secrets.into_iter().filter(|secret| !secret.is_empty()) {
                    message = message.replace(secret, "[redacted]");
                }
                const STALE_IMPORT: &str = "the imported workspace was removed or replaced. Refresh projects before retrying";
                if matches!(self, Self::Destination) && message == STALE_IMPORT {
                    return Err(self
                        .error(message)
                        .with_data(json!({"reason":"staleImport"})));
                }
                Err(self.error(message))
            }
            (Some(result), None) => match self {
                Self::Source if result.as_object().is_some_and(|object| object.is_empty()) => {
                    Ok(None)
                }
                Self::Source => Err(self.error("invalid completion result")),
                Self::Destination => {
                    let field = |key: &str| {
                        result[key]
                            .as_str()
                            .filter(|s| !s.trim().is_empty())
                            .map(str::to_owned)
                            .ok_or_else(|| self.error(format!("completed without {key}")))
                    };
                    Ok(Some(TransferResult {
                        workspace_path: field("path")?,
                        workspace_id: field("workspaceId")?,
                    }))
                }
            },
            _ => Err(self.error("invalid completion status")),
        }
    }
}

struct Writer {
    sink: AsyncMutex<SplitSink<client::GitSocket, Message>>,
    completed: AtomicBool,
}

impl Writer {
    fn new(sink: SplitSink<client::GitSocket, Message>) -> Self {
        Self {
            sink: AsyncMutex::new(sink),
            completed: AtomicBool::new(false),
        }
    }
}

async fn relay(
    source: client::GitConnection,
    destination: client::GitConnection,
    secrets: [&str; 2],
    report: Report<'_>,
) -> Result<TransferResult, Error> {
    let (source_writer, source_reader) = source.socket.split();
    let (destination_writer, destination_reader) = destination.socket.split();
    let source_writer = Writer::new(source_writer);
    let destination_writer = Writer::new(destination_writer);
    let progress = Mutex::new(Instant::now());
    let transfer = async {
        let (_, destination) = tokio::try_join!(
            forward(
                Peer::Source,
                source_reader,
                &source_writer,
                &destination_writer,
                &progress,
                secrets,
                report
            ),
            forward(
                Peer::Destination,
                destination_reader,
                &destination_writer,
                &source_writer,
                &progress,
                secrets,
                report
            ),
        )?;
        destination.ok_or_else(|| Peer::Destination.error("completed without a workspace path"))
    };
    tokio::select! {
        result = transfer => result,
        _ = wait_for_idle(&progress) => Err(Error::transport("Git workspace transfer stalled for five minutes. Retry the transfer.")),
    }
    // Both WebSockets are dropped here, including on errors or idle timeout.
}

async fn forward(
    peer: Peer,
    mut reader: SplitStream<client::GitSocket>,
    own: &Writer,
    other: &Writer,
    progress: &Mutex<Instant>,
    secrets: [&str; 2],
    report: Report<'_>,
) -> Result<Option<TransferResult>, Error> {
    let mut eof = false;
    while let Some(message) = reader.next().await {
        match message.map_err(|_| peer.error("stream read failed"))? {
            Message::Binary(data) => {
                if eof || data.len() > client::GIT_FRAME_LIMIT {
                    return Err(peer.error("invalid binary frame"));
                }
                eof = data.is_empty();
                *progress.lock().unwrap() = Instant::now();
                let sent = timeout(WRITE_TIMEOUT, async {
                    let mut sink = other.sink.lock().await;
                    if other.completed.load(Ordering::Relaxed) {
                        return false;
                    }
                    sink.send(Message::Binary(data)).await.is_ok()
                })
                .await
                .map_err(|_| peer.error("stream write timed out"))?;
                // A server can already have finished when the opposite EOF
                // arrives. Its status still has to be read for the relay to succeed.
                if !sent && !eof {
                    return Err(peer.error("stream write failed"));
                }
            }
            Message::Text(status) => {
                // Destination progress can arrive after Git EOF during checkout and setup.
                // Never forward terminal output into the source's Git stream.
                if let Peer::Destination = peer {
                    if let Ok(mut event) = serde_json::from_str::<TransferProgress>(&status) {
                        for secret in secrets.into_iter().filter(|secret| !secret.is_empty()) {
                            event.output = event.output.replace(secret, "[redacted]");
                        }
                        report(event);
                        *progress.lock().unwrap() = Instant::now();
                        continue;
                    }
                }
                let result = peer.status(&status, secrets)?;
                if !eof {
                    return Err(peer.error("completed before sending end of stream"));
                }
                own.completed.store(true, Ordering::Relaxed);
                *progress.lock().unwrap() = Instant::now();
                return Ok(result);
            }
            Message::Ping(_) => {
                // Tungstenite queues the matching pong on read.
                timeout(WRITE_TIMEOUT, async { own.sink.lock().await.flush().await })
                    .await
                    .map_err(|_| peer.error("heartbeat reply timed out"))?
                    .map_err(|_| peer.error("heartbeat reply failed"))?;
            }
            Message::Pong(_) => {}
            Message::Close(_) => break,
            Message::Frame(_) => return Err(peer.error("unexpected stream frame")),
        }
    }
    Err(peer.error("stream closed before reporting its result"))
}

async fn wait_for_idle(progress: &Mutex<Instant>) {
    loop {
        let deadline = *progress.lock().unwrap() + IDLE_TIMEOUT;
        sleep_until(deadline).await;
        if progress.lock().unwrap().elapsed() >= IDLE_TIMEOUT {
            break;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::net::{TcpListener, TcpStream};
    use tokio_tungstenite::{
        accept_hdr_async,
        tungstenite::handshake::server::{Request, Response},
        WebSocketStream,
    };

    const SOURCE_TOKEN: &str = "source-stream-token";
    const DESTINATION_TOKEN: &str = "destination-stream-token";
    const TEST_TIMEOUT: Duration = Duration::from_secs(5);
    type Server = WebSocketStream<TcpStream>;

    async fn pair(token: &str) -> (client::GitConnection, Server) {
        let (client, server) = socket_pair(token).await;
        (client.into(), server)
    }

    async fn socket_pair(token: &str) -> (client::Socket, Server) {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let port = listener.local_addr().unwrap().port();
        let accept = async {
            let (connection, _) = listener.accept().await.unwrap();
            accept_hdr_async(connection, |request: &Request, response: Response| {
                assert_eq!(request.uri().to_string(), "/api/workspace-git");
                assert_eq!(request.headers()["x-amber-stream"], token);
                assert!(!request.headers().contains_key("origin"));
                assert!(!request.headers().contains_key("cookie"));
                Ok(response)
            })
            .await
            .unwrap()
        };
        let (client, server) = timeout(TEST_TIMEOUT, async {
            tokio::join!(client::connect_local_git(port, token), accept)
        })
        .await
        .unwrap();
        (client.unwrap(), server)
    }

    async fn receive(peer: &mut Server) -> Message {
        peer.next().await.unwrap().unwrap()
    }

    async fn binary(peer: &mut Server, bytes: Vec<u8>) {
        peer.send(Message::Binary(bytes.into())).await.unwrap();
    }

    async fn status(peer: &mut Server, value: Value) {
        peer.send(Message::text(value.to_string())).await.unwrap();
    }

    async fn assert_closed(peer: &mut Server) {
        assert!(matches!(
            peer.next().await,
            None | Some(Err(_)) | Some(Ok(Message::Close(_)))
        ));
    }

    #[tokio::test]
    async fn cancellation_closes_only_the_requested_transfer() {
        let transfers = ActiveTransfers::default();
        let (source, mut sender) = pair(SOURCE_TOKEN).await;
        let (destination, mut receiver) = pair(DESTINATION_TOKEN).await;
        let git = async {
            binary(&mut sender, vec![1]).await;
            assert_eq!(receive(&mut receiver).await, Message::binary(vec![1]));
            transfers.cancel("another");
            binary(&mut sender, vec![2]).await;
            assert_eq!(receive(&mut receiver).await, Message::binary(vec![2]));
            transfers.cancel("push");
            assert_closed(&mut sender).await;
            assert_closed(&mut receiver).await;
        };
        let (result, _) = timeout(TEST_TIMEOUT, async {
            tokio::join!(
                transfers.run(
                    "push",
                    relay(
                        source,
                        destination,
                        [SOURCE_TOKEN, DESTINATION_TOKEN],
                        &|_| {}
                    )
                ),
                git
            )
        })
        .await
        .unwrap();
        assert!(matches!(result, Ok(None)));
        assert!(transfers.0.lock().unwrap().is_empty());
    }

    #[tokio::test]
    async fn native_prepare_reports_an_actionable_error_from_an_old_helper() {
        let (socket, mut server) = socket_pair(SOURCE_TOKEN).await;
        let params =
            json!({"workspaceId": "checkout", "requestId": "transfer", "expectedCommit": "HEAD"});
        let rpc_server = async {
            for method in [crate::identity::legacy_method(PREPARE_SOURCE)] {
                let message = receive(&mut server).await;
                let request: Value = serde_json::from_str(message.to_text().unwrap()).unwrap();
                assert_eq!(request["method"], method);
                assert_eq!(request["params"], params);
                status(
                    &mut server,
                    json!({
                        "jsonrpc": "2.0", "id": request["id"],
                        "error": {"code": -32601, "message": "method not supported"},
                    }),
                )
                .await;
            }
            assert_closed(&mut server).await;
        };
        let (result, _) = timeout(TEST_TIMEOUT, async {
            tokio::join!(
                prepare_remote(socket, PREPARE_SOURCE, params.clone(), true),
                rpc_server
            )
        })
        .await
        .unwrap();
        let error = Peer::Source.prepare_error(result.unwrap_err());
        assert!(error
            .to_string()
            .contains("Update Amber or the helper on that host"));
    }

    #[tokio::test]
    async fn relays_binary_and_eof_in_both_directions_and_keeps_status_local() {
        let (source, mut source_server) = pair(SOURCE_TOKEN).await;
        let (destination, mut destination_server) = pair(DESTINATION_TOKEN).await;
        let chunk = vec![0xa5; client::GIT_FRAME_LIMIT];
        let source_git = async {
            source_server
                .send(Message::Ping(b"source".as_slice().into()))
                .await
                .unwrap();
            assert_eq!(
                receive(&mut source_server).await,
                Message::Pong(b"source".as_slice().into())
            );
            for _ in 0..4 {
                binary(&mut source_server, chunk.clone()).await;
            }
            binary(&mut source_server, vec![]).await;
            assert_eq!(receive(&mut source_server).await.into_data(), b"want"[..]);
            assert_eq!(
                receive(&mut source_server).await,
                Message::Binary(Vec::new().into())
            );
            status(&mut source_server, json!({"result": {}})).await;
            assert_closed(&mut source_server).await;
        };
        let destination_git = async {
            for _ in 0..4 {
                assert_eq!(
                    receive(&mut destination_server).await,
                    Message::Binary(chunk.clone().into())
                );
            }
            assert_eq!(
                receive(&mut destination_server).await,
                Message::Binary(Vec::new().into())
            );
            destination_server
                .send(Message::Ping(b"destination".as_slice().into()))
                .await
                .unwrap();
            assert_eq!(
                receive(&mut destination_server).await,
                Message::Pong(b"destination".as_slice().into())
            );
            status(
                &mut destination_server,
                json!({"stage": "transfer", "output":"Counting objects"}),
            )
            .await;
            binary(&mut destination_server, b"want".to_vec()).await;
            binary(&mut destination_server, vec![]).await;
            status(
                &mut destination_server,
                json!({"stage": "create", "output":DESTINATION_TOKEN}),
            )
            .await;
            status(
                &mut destination_server,
                json!({"result": {"path": "/worktrees/import", "workspaceId":"import-id"}}),
            )
            .await;
            assert_closed(&mut destination_server).await;
        };
        let output = Mutex::new(Vec::new());
        let report = |event: TransferProgress| output.lock().unwrap().push(event.output);
        let (result, _, _) = timeout(TEST_TIMEOUT, async {
            tokio::join!(
                relay(
                    source,
                    destination,
                    [SOURCE_TOKEN, DESTINATION_TOKEN],
                    &report
                ),
                source_git,
                destination_git
            )
        })
        .await
        .unwrap();
        assert_eq!(result.unwrap().workspace_path, "/worktrees/import");
        assert_eq!(*output.lock().unwrap(), ["Counting objects", "[redacted]"]);
    }

    #[tokio::test]
    async fn drains_destination_after_source_reports_success_and_disconnects() {
        let (source, mut source_server) = pair(SOURCE_TOKEN).await;
        let (destination, mut destination_server) = pair(DESTINATION_TOKEN).await;
        let git = async {
            binary(&mut source_server, vec![]).await;
            status(&mut source_server, json!({"result": {}})).await;
            drop(source_server);

            assert_eq!(
                receive(&mut destination_server).await,
                Message::Binary(Vec::new().into())
            );
            binary(&mut destination_server, vec![]).await;
            status(
                &mut destination_server,
                json!({"result": {"path": "/worktrees/import", "workspaceId":"import-id"}}),
            )
            .await;
        };
        let (result, _) = timeout(TEST_TIMEOUT, async {
            tokio::join!(
                relay(
                    source,
                    destination,
                    [SOURCE_TOKEN, DESTINATION_TOKEN],
                    &|_| {}
                ),
                git
            )
        })
        .await
        .unwrap();
        assert_eq!(result.unwrap().workspace_path, "/worktrees/import");
    }

    #[test]
    fn identifies_stale_destination_receipts_and_requires_workspace_identity() {
        let status = json!({"error":"the imported workspace was removed or replaced. Refresh projects before retrying"}).to_string();
        let error = Peer::Destination.status(&status, ["", ""]).err().unwrap();
        assert_eq!(error.to_jsonrpc_value()["data"]["reason"], "staleImport");
        assert!(Peer::Destination
            .status(
                &json!({"result":{"path":"/worktrees/new"}}).to_string(),
                ["", ""]
            )
            .is_err());
    }

    #[tokio::test]
    async fn error_status_terminates_both_sockets_and_redacts_tokens() {
        let (source, mut source_server) = pair(SOURCE_TOKEN).await;
        let (destination, mut destination_server) = pair(DESTINATION_TOKEN).await;
        let git = async {
            binary(&mut destination_server, vec![]).await;
            status(
                &mut destination_server,
                json!({"error": format!("checkout failed ({DESTINATION_TOKEN})")}),
            )
            .await;
            assert_eq!(
                receive(&mut source_server).await,
                Message::Binary(Vec::new().into())
            );
            assert_closed(&mut source_server).await;
            assert_closed(&mut destination_server).await;
        };
        let (result, _) = timeout(TEST_TIMEOUT, async {
            tokio::join!(
                relay(
                    source,
                    destination,
                    [SOURCE_TOKEN, DESTINATION_TOKEN],
                    &|_| {}
                ),
                git
            )
        })
        .await
        .unwrap();
        assert_eq!(
            result.err().unwrap().to_string(),
            "Destination Git transfer: checkout failed ([redacted])"
        );
    }

    #[tokio::test]
    async fn rejects_frames_after_eof_oversize_frames_and_disconnects_without_status() {
        for invalid in [
            Some(vec![0; client::GIT_FRAME_LIMIT + 1]),
            Some(vec![1]),
            None,
        ] {
            let (source, mut source_server) = pair(SOURCE_TOKEN).await;
            let (destination, mut destination_server) = pair(DESTINATION_TOKEN).await;
            if invalid
                .as_ref()
                .is_none_or(|data| data.len() <= client::GIT_FRAME_LIMIT)
            {
                binary(&mut source_server, vec![]).await;
            }
            if let Some(data) = invalid {
                binary(&mut source_server, data).await;
            }
            drop(source_server);
            assert!(timeout(
                TEST_TIMEOUT,
                relay(
                    source,
                    destination,
                    [SOURCE_TOKEN, DESTINATION_TOKEN],
                    &|_| {}
                )
            )
            .await
            .unwrap()
            .is_err());
            if let Some(Ok(message)) = destination_server.next().await {
                assert_eq!(message, Message::Binary(Vec::new().into()));
                assert_closed(&mut destination_server).await;
            }
        }
    }

    #[tokio::test(start_paused = true)]
    async fn data_progress_extends_the_idle_deadline() {
        let started = Instant::now();
        let progress = Mutex::new(started);
        let update = async {
            tokio::time::sleep(IDLE_TIMEOUT - Duration::from_secs(1)).await;
            *progress.lock().unwrap() = Instant::now();
        };
        tokio::join!(wait_for_idle(&progress), update);
        assert_eq!(started.elapsed(), 2 * IDLE_TIMEOUT - Duration::from_secs(1));
    }
}
