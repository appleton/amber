use super::{
    bridge,
    client::{ClientOrigin, GitConnection, Socket},
    profiles,
    tunnel::Tunnel,
    State,
};
use crate::helper::{send_helper_request, HelperJsonRpcError as Error};
use futures_util::{
    future::{BoxFuture, Shared},
    stream, FutureExt, StreamExt,
};
use serde::Serialize;
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::Duration,
};
use tauri::{AppHandle, Manager, Webview};
use tokio::sync::{mpsc, Mutex as AsyncMutex};
use uuid::Uuid;

// Desktop operation. The raw helper RPCs stay behind this projection.
const LIST_AGENTS: &str = "amber/acpNav/listAgents";
const VERIFY_AGENT: &str = "amber/acpNav/verifyAgent";
const LIST_AGENT_SERVERS: &str = "amber/acpNav/listAgentServers";
const AGENT_STATE: &str = "amber/conversation/agent/state";
const REFRESH_AGENT_CONFIG: &str = "amber/conversation/agent/refreshConfig";

// The branch prefix belongs to the initiating desktop. Scope it to this
// operation so other clients of the remote helper retain their own settings.
pub(super) async fn with_branch_prefix(
    app: &AppHandle,
    method: &str,
    params: Value,
) -> Result<Value, Error> {
    apply_branch_prefix(
        method,
        params,
        send_helper_request(app, "amber/acpNav/getWorktreeBranchPrefix", json!({})),
    )
    .await
}

async fn apply_branch_prefix(
    method: &str,
    mut params: Value,
    preference: impl std::future::Future<Output = Result<Value, Error>>,
) -> Result<Value, Error> {
    if matches!(
        method,
        "amber/acpNav/prepareWorktree"
            | "amber/acpNav/createWorktree"
            | "amber/acpNav/renameProject"
            | "amber/acpNav/importWorkspace"
            | super::git_transfer::PREPARE_DESTINATION
    ) {
        let state = preference.await?;
        let prefix = state["prefix"]
            .as_str()
            .ok_or_else(|| Error::transport("Could not read the workspace branch prefix"))?;
        params
            .as_object_mut()
            .ok_or_else(|| Error::transport("Invalid workspace parameters"))?
            .insert("branchPrefix".into(), json!(prefix));
    }
    Ok(params)
}

#[derive(Clone)]
struct Connection {
    store: String,
    home_directory: Shared<BoxFuture<'static, Option<String>>>,
    sender: mpsc::Sender<bridge::Command>,
}

type Slot = Arc<AsyncMutex<Option<Connection>>>;

#[derive(Default)]
pub(super) struct Connections(Mutex<HashMap<Uuid, Slot>>);

impl Connections {
    pub(super) fn forget(&self, id: Uuid) {
        self.0.lock().unwrap().remove(&id);
    }

    fn ensure_current(&self, id: Uuid, slot: &Slot) -> Result<(), Error> {
        if self
            .0
            .lock()
            .unwrap()
            .get(&id)
            .is_some_and(|current| Arc::ptr_eq(current, slot))
        {
            Ok(())
        } else {
            Err(Error::transport("Remote profile changed during connection"))
        }
    }

    fn slot(&self, id: Uuid) -> Slot {
        self.0.lock().unwrap().entry(id).or_default().clone()
    }
}

fn authorize(label: &str, method: &str) -> Result<(), Error> {
    if label != "main" {
        return Err(Error::transport(
            "Project host calls require the local main window",
        ));
    }
    match method {
        LIST_AGENTS
        | VERIFY_AGENT
        | "amber/workspaceFiles/list"
        | "amber/github/worktreeStatuses"
        | "amber/github/prUrl"
        | "amber/github/prDetail"
        | "amber/acpNav/renameProject"
        | "amber/acpNav/removeWorktree"
        | "amber/acpNav/list"
        | "amber/acpNav/verifyWorkspaceImport"
        | "amber/acpNav/workspaceRevision"
        | "amber/acpNav/workspaceBundleBase"
        | "amber/acpNav/exportWorkspace"
        | "amber/acpNav/readWorkspaceBundle"
        | "amber/acpNav/writeWorkspaceBundle"
        | "amber/acpNav/importWorkspace"
        | "amber/acpNav/releaseWorkspaceBundle" => Ok(()),
        _ => Err(Error::method_not_found()),
    }
}

#[tauri::command]
pub async fn project_host_call(
    window: Webview,
    host_id: String,
    method: String,
    params: Value,
    request_keychain_access: Option<bool>,
) -> Result<Value, Error> {
    authorize(window.label(), &method)?;
    let app = window.app_handle();
    if method == LIST_AGENTS {
        let id =
            Uuid::parse_str(&host_id).map_err(|_| Error::transport("Invalid remote host ID"))?;
        return list_agents(project_connection(app, id, true).await?.sender).await;
    }
    if method == VERIFY_AGENT {
        let agent_server = params["agentServer"]
            .as_str()
            .filter(|id| !id.trim().is_empty())
            .ok_or_else(|| AgentVerificationFailure::Unknown.error())?;
        let id =
            Uuid::parse_str(&host_id).map_err(|_| AgentVerificationFailure::Unknown.error())?;
        let connection = project_connection(app, id, true)
            .await
            .map_err(|_| AgentVerificationFailure::Unknown.error())?;
        verify_agent(connection.sender, agent_server).await?;
        return Ok(Value::Null);
    }
    if host_id == "local" {
        return send_helper_request(app, &method, params).await;
    }
    let id = Uuid::parse_str(&host_id).map_err(|_| Error::transport("Invalid remote host ID"))?;
    let background = method == "amber/github/worktreeStatuses"
        || (method == "amber/acpNav/list" && !request_keychain_access.unwrap_or(false));
    let connection = project_connection(app, id, background).await?;
    let params = with_branch_prefix(app, &method, params).await?;
    let list = method == "amber/acpNav/list";
    let request = tokio::time::timeout(
        Duration::from_secs(210),
        bridge::call(connection.sender, method, params, false),
    );
    let timeout = |_| Error::transport("Project request timed out; outcome unknown");
    if !list {
        return request.await.map_err(timeout)?;
    }
    let (response, home) = tokio::join!(request, connection.home_directory);
    let mut catalog = response.map_err(timeout)??;
    if let (Some(fields), Some(path)) = (catalog.as_object_mut(), home) {
        fields.insert("homeDirectory".into(), Value::String(path));
    }
    Ok(catalog)
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct AgentCatalog {
    agents: Vec<AgentDescriptor>,
    #[serde(skip_serializing_if = "Option::is_none")]
    default_agent_server: Option<String>,
}

#[derive(Serialize)]
struct AgentDescriptor {
    id: String,
    name: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    authenticated: Option<bool>,
}

async fn list_agents(sender: mpsc::Sender<bridge::Command>) -> Result<Value, Error> {
    let catalog = tokio::time::timeout(
        Duration::from_secs(12),
        bridge::call(sender.clone(), LIST_AGENT_SERVERS.into(), json!({}), false),
    )
    .await
    .map_err(|_| Error::transport("Remote agent discovery timed out"))?
    .map_err(|_| Error::transport("Could not list agents on the remote host"))?;
    let mut ids: Vec<String> = match catalog.get("agentServers") {
        Some(Value::Object(servers)) => servers
            .keys()
            .filter(|id| id.as_str() != "local")
            .cloned()
            .collect(),
        Some(Value::Null) => Vec::new(),
        _ => return Err(Error::transport("Invalid remote agent catalog")),
    };
    ids.sort();
    let default_agent_server = catalog["defaultAgentServer"]
        .as_str()
        .filter(|id| ids.iter().any(|configured| configured == id))
        .map(str::to_owned);
    drop(catalog);

    let agents = stream::iter(ids)
        .map(|id| {
            let sender = sender.clone();
            async move {
                let state = tokio::time::timeout(
                    Duration::from_secs(3),
                    bridge::call(
                        sender,
                        AGENT_STATE.into(),
                        json!({ "agentServer": id }),
                        false,
                    ),
                )
                .await
                .ok()
                .and_then(Result::ok);
                agent_descriptor(id, state.as_ref())
            }
        })
        .buffered(8)
        .collect()
        .await;
    Ok(json!(AgentCatalog {
        agents,
        default_agent_server,
    }))
}

fn agent_descriptor(id: String, state: Option<&Value>) -> AgentDescriptor {
    let state = state.filter(|state| state["agentServer"].as_str() == Some(id.as_str()));
    let name = state
        .and_then(|state| state["info"]["title"].as_str())
        .filter(|title| !title.trim().is_empty())
        .unwrap_or(&id)
        .to_owned();
    let authenticated = match state.and_then(|state| state["readiness"].as_str()) {
        Some("ready") => Some(true),
        Some("authenticationRequired") => Some(false),
        // Idle can carry cached metadata, but only a completed probe reports readiness.
        _ => None,
    };
    AgentDescriptor {
        id,
        name,
        authenticated,
    }
}

enum AgentVerificationFailure {
    AuthenticationRequired,
    Failed,
    Unknown,
}

impl AgentVerificationFailure {
    fn error(self) -> Error {
        let (reason, message) = match self {
            Self::AuthenticationRequired => (
                "authenticationRequired",
                "The selected agent needs you to sign in.",
            ),
            Self::Failed => ("failed", "The selected agent failed its readiness check. Open Settings > Agents, select the destination host, and try again."),
            Self::Unknown => ("unknown", "Could not verify the selected agent is ready. Open Settings > Agents, select the destination host, and try again."),
        };
        Error::transport(message).with_data(json!({ "reason": reason }))
    }
}

async fn verify_agent(
    sender: mpsc::Sender<bridge::Command>,
    agent_server: &str,
) -> Result<(), Error> {
    let unknown = || AgentVerificationFailure::Unknown.error();
    let state = tokio::time::timeout(
        Duration::from_secs(65),
        bridge::call(
            sender,
            REFRESH_AGENT_CONFIG.into(),
            json!({ "agentServer": agent_server }),
            false,
        ),
    )
    .await
    .map_err(|_| unknown())?
    .map_err(|_| unknown())?;
    if state["agentServer"].as_str() != Some(agent_server) {
        return Err(unknown());
    }
    match state["readiness"].as_str() {
        Some("ready") if state["error"].is_null() => Ok(()),
        Some("authenticationRequired") => {
            Err(AgentVerificationFailure::AuthenticationRequired.error())
        }
        Some("failed") => Err(AgentVerificationFailure::Failed.error()),
        _ => Err(unknown()),
    }
}

async fn project_connection(
    app: &AppHandle,
    id: Uuid,
    background: bool,
) -> Result<Connection, Error> {
    let registry = app.state::<State>();
    let slot = enrolled_slot(app, id).await?;
    let mut cached = slot.lock().await;
    registry.projects.ensure_current(id, &slot)?;
    let profile = lookup_profile(app, id)?;
    if let Some(connection) = cached.as_ref() {
        if !connection.sender.is_closed() && profile.store_id.as_deref() == Some(&connection.store)
        {
            return Ok(connection.clone());
        }
    }
    *cached = None;
    let (session, ws) = Session::open(app, profile, slot.clone(), background).await?;
    let _lock = registry.lifecycle.lock().await;
    session.check_current(app, &registry)?;
    let (sender, requests) = mpsc::channel(128);
    let _ = sender.try_send(bridge::Command::Namespace(session.legacy_rpc));
    tauri::async_runtime::spawn(async move {
        let _lease = session.tunnel;
        bridge::run(ws, requests, Duration::from_secs(12), true).await;
    });
    // Resolve HOME alongside the first catalog request, once per connection.
    // Older helpers and slow metadata requests must not prevent listing projects.
    let home_directory = async move {
        let me = tokio::time::timeout(Duration::from_secs(2), session.client.me(&session.cookie))
            .await
            .ok()?
            .ok()?;
        me["homeDirectory"]
            .as_str()
            .filter(|path| path.starts_with('/'))
            .map(str::to_owned)
    }
    .boxed()
    .shared();
    let connection = Connection {
        store: session.store,
        sender,
        home_directory,
    };
    *cached = Some(connection.clone());
    Ok(connection)
}

pub(super) struct Session {
    pub(super) legacy_rpc: bool,
    id: Uuid,
    slot: Slot,
    client: ClientOrigin,
    tunnel: Option<Arc<Tunnel>>,
    git_ssh_target: Option<String>,
    cookie: String,
    store: String,
}

impl Session {
    pub(super) async fn for_transfer(app: &AppHandle, id: Uuid) -> Result<(Self, Socket), Error> {
        let slot = enrolled_slot(app, id).await?;
        let profile = lookup_profile(app, id)?;
        Self::open(app, profile, slot, false).await
    }

    async fn open(
        app: &AppHandle,
        profile: profiles::Profile,
        slot: Slot,
        background: bool,
    ) -> Result<(Self, Socket), Error> {
        let id = profile.id;
        let credential_profile = profile.clone();
        let credential_app = app.clone();
        let token = tauri::async_runtime::spawn_blocking(move || {
            if background {
                profiles::get_noninteractive(&credential_app, &credential_profile)
            } else {
                profiles::get(&credential_app, &credential_profile)
            }
        })
        .await
        .map_err(|_| Error::transport("Could not check the host credential"))?
        .map_err(|message| {
            Error::transport(message)
                .with_data(serde_json::json!({ "reason": "keychainUnavailable" }))
        })?;
        let (client, tunnel) = app.state::<State>().connection(&profile).await?;
        if tunnel.is_some() {
            client.check_unauthenticated().await?;
        }
        let cookie = client.session(&token).await?;
        let (ws, capability) = client.connect(&cookie).await?;
        let store = capability["storeId"]
            .as_str()
            .ok_or_else(|| Error::transport("Missing remote store ID"))?
            .to_owned();
        // Enrollment or removal may have completed during the network handshake.
        // Confirm this is still the enrolled connection before routing its first request.
        let registry = app.state::<State>();
        let _lock = registry.lifecycle.lock().await;
        registry.projects.ensure_current(id, &slot)?;
        profiles::update(app, |profiles| {
            let profile = profiles
                .iter_mut()
                .find(|profile| profile.id == id)
                .ok_or("Remote server removed")?;
            pin_store(&mut profile.store_id, &store)
        })
        .map_err(|message| {
            if message == STORE_CHANGED {
                store_changed()
            } else {
                Error::from(message)
            }
        })?;
        Ok((
            Self {
                legacy_rpc: capability["rpcNamespace"] != "amber",
                id,
                slot,
                client,
                tunnel,
                git_ssh_target: match profile.transport {
                    profiles::Transport::Tailscale => profile.ssh_target,
                    profiles::Transport::Ssh => None,
                },
                cookie,
                store,
            },
            ws,
        ))
    }

    pub(super) async fn connect_git(
        &self,
        app: &AppHandle,
        stream_token: &str,
    ) -> Result<GitConnection, Error> {
        self.verify_current(app).await?;
        let proxy = self
            .git_ssh_target
            .as_deref()
            .and_then(|target| super::ssh_setup::ssh::git_proxy(target).ok());
        let socket = self
            .client
            .connect_git(&self.cookie, &self.store, stream_token, proxy)
            .await?;
        self.verify_current(app).await?;
        Ok(socket)
    }

    pub(super) async fn verify_current(&self, app: &AppHandle) -> Result<(), Error> {
        let registry = app.state::<State>();
        let _lock = registry.lifecycle.lock().await;
        self.check_current(app, &registry)
    }

    fn check_current(&self, app: &AppHandle, registry: &State) -> Result<(), Error> {
        registry.projects.ensure_current(self.id, &self.slot)?;
        let profile = lookup_profile(app, self.id)?;
        if profile.store_id.as_deref() != Some(self.store.as_str()) {
            return Err(store_changed());
        }
        Ok(())
    }
}

async fn enrolled_slot(app: &AppHandle, id: Uuid) -> Result<Slot, Error> {
    let registry = app.state::<State>();
    let _lock = registry.lifecycle.lock().await;
    lookup_profile(app, id)?;
    Ok(registry.projects.slot(id))
}

fn lookup_profile(app: &AppHandle, id: Uuid) -> Result<profiles::Profile, Error> {
    profiles::list(app)?
        .into_iter()
        .find(|p| p.id == id)
        .ok_or_else(|| Error::transport("Unknown remote server"))
}

const STORE_CHANGED: &str = "Remote store changed. Open the host to reconnect.";

fn store_changed() -> Error {
    Error::transport(STORE_CHANGED).with_data(serde_json::json!({"reason":"storeChanged"}))
}

fn pin_store(previous: &mut Option<String>, store: &str) -> Result<(), String> {
    match previous {
        Some(id) if id != store => Err(STORE_CHANGED.into()),
        Some(_) => Ok(()),
        None => {
            *previous = Some(store.to_owned());
            Ok(())
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn remote_branches_use_the_desktop_preference_only_when_needed() {
        for method in [
            "prepareWorktree",
            "createWorktree",
            "renameProject",
            "importWorkspace",
            "prepareGitDestination",
        ] {
            for prefix in ["andy/", ""] {
                let result = apply_branch_prefix(
                    &format!("amber/acpNav/{method}"),
                    json!({"path":"repo", "branchPrefix":"old/"}),
                    async { Ok(json!({"prefix":prefix})) },
                )
                .await
                .unwrap();
                assert_eq!(result, json!({"path":"repo", "branchPrefix":prefix}));
            }
        }
        let unchanged = apply_branch_prefix("amber/acpNav/list", json!({}), async {
            panic!("unrelated RPC read the local preference")
        })
        .await
        .unwrap();
        assert_eq!(unchanged, json!({}));
    }

    #[test]
    fn pin_store_and_fence_forgotten_connections() {
        let mut pinned = None;
        pin_store(&mut pinned, "first").unwrap();
        pin_store(&mut pinned, "first").unwrap();
        assert!(pin_store(&mut pinned, "replacement").is_err());
        assert_eq!(pinned.as_deref(), Some("first"));

        let id = Uuid::new_v4();
        let registry = Connections::default();
        let previous = registry.slot(id);
        registry.forget(id);
        let current = registry.slot(id);
        assert!(registry.ensure_current(id, &previous).is_err());
        registry.ensure_current(id, &current).unwrap();
    }

    #[test]
    fn only_main_can_route_specific_project_methods() {
        for method in [
            "list",
            "listAgents",
            "verifyAgent",
            "verifyWorkspaceImport",
            "workspaceRevision",
            "renameProject",
            "removeWorktree",
            "workspaceBundleBase",
            "exportWorkspace",
            "readWorkspaceBundle",
            "writeWorkspaceBundle",
            "importWorkspace",
            "releaseWorkspaceBundle",
        ] {
            let method = format!("amber/acpNav/{method}");
            assert!(authorize("main", &method).is_ok());
            for label in ["remote-abc-1", "licenses", "changelog", "main-2"] {
                assert!(authorize(label, &method).is_err());
            }
        }
        assert!(authorize("main", "amber/workspaceFiles/list").is_ok());
        assert!(authorize("remote-abc-1", "amber/workspaceFiles/list").is_err());
        assert!(authorize("main", "amber/workspaceFiles/write").is_err());
        for method in ["worktreeStatuses", "prUrl", "prDetail"] {
            let method = format!("amber/github/{method}");
            assert!(authorize("main", &method).is_ok());
            assert!(authorize("remote-abc-1", &method).is_err());
        }
        for method in [
            "amber/github/setToken",
            "amber/jsonrpc/request",
            LIST_AGENT_SERVERS,
            AGENT_STATE,
            REFRESH_AGENT_CONFIG,
            "amber/acpNav/prepareGitSource",
            "amber/acpNav/prepareGitDestination",
            "list",
            "amber/acpNav/importWorkspace/",
        ] {
            assert!(authorize("main", method).is_err());
        }
    }

    #[tokio::test]
    async fn agent_catalog_projects_config_and_readiness_before_returning() {
        let (sender, mut requests) = mpsc::channel(8);
        let call = tokio::spawn(list_agents(sender));
        let Some(bridge::Command::Request(method, params, Some(reply))) = requests.recv().await
        else {
            panic!("expected agent inventory request");
        };
        assert_eq!(method, LIST_AGENT_SERVERS);
        assert_eq!(params, json!({}));
        reply
            .send(Ok(json!({
                "agentServers": {
                    "local": {"type": "local"},
                    "ready": {"env": {"API_KEY": "private"}, "command": "private"},
                    "signed-out": {},
                    "unknown": {},
                    "old-helper": {}
                },
                "defaultAgentServer": "ready",
                "default_agent_server_pinned": true
            })))
            .unwrap();

        for (id, readiness) in [
            ("old-helper", None),
            ("ready", Some("ready")),
            ("signed-out", Some("authenticationRequired")),
            ("unknown", Some("idle")),
        ] {
            let Some(bridge::Command::Request(method, params, Some(reply))) = requests.recv().await
            else {
                panic!("expected passive agent state request");
            };
            assert_eq!(method, AGENT_STATE);
            assert_eq!(params, json!({ "agentServer": id }));
            reply
                .send(match readiness {
                    Some(readiness) => Ok(json!({
                        "agentServer": id,
                        "readiness": readiness,
                        "info": {"title": "Remote Codex", "_meta": {"private": "private"}},
                        "options": ["private"],
                        "authMethods": ["private"]
                    })),
                    None => Err(Error::method_not_found()),
                })
                .unwrap();
        }

        assert_eq!(
            call.await.unwrap().unwrap(),
            json!({
                "agents": [
                    {"id": "old-helper", "name": "old-helper"},
                    {"id": "ready", "name": "Remote Codex", "authenticated": true},
                    {"id": "signed-out", "name": "Remote Codex", "authenticated": false},
                    {"id": "unknown", "name": "Remote Codex"}
                ],
                "defaultAgentServer": "ready"
            })
        );
    }

    #[tokio::test]
    async fn verify_agent_requires_ready_and_discards_helper_details() {
        for (readiness, reason) in [
            ("ready", None),
            ("authenticationRequired", Some("authenticationRequired")),
            ("failed", Some("failed")),
            ("idle", Some("unknown")),
            ("connecting", Some("unknown")),
            ("mismatched", Some("unknown")),
            ("unsupported", Some("unknown")),
        ] {
            let (sender, mut requests) = mpsc::channel(1);
            let call = tokio::spawn(verify_agent(sender, "selected"));
            let Some(bridge::Command::Request(method, params, Some(reply))) = requests.recv().await
            else {
                panic!("expected one selected-agent probe");
            };
            assert_eq!(method, REFRESH_AGENT_CONFIG);
            assert_eq!(params, json!({ "agentServer": "selected" }));
            reply
                .send(if readiness == "unsupported" {
                    Err(Error::transport("private helper failure")
                        .with_data(json!({"secret": "private"})))
                } else {
                    Ok(json!({
                        "agentServer": if readiness == "mismatched" { "other" } else { "selected" },
                        "readiness": if readiness == "mismatched" { "ready" } else { readiness },
                        "options": ["private"]
                    }))
                })
                .unwrap();

            let result = call.await.unwrap();
            match reason {
                None => result.unwrap(),
                Some(reason) => {
                    let error = result.unwrap_err().to_jsonrpc_value();
                    assert_eq!(error["data"], json!({ "reason": reason }));
                    let message = error["message"].as_str().unwrap();
                    assert_eq!(
                        message.contains("Settings > Agents"),
                        reason != "authenticationRequired"
                    );
                    assert!(!message.contains("private"));
                }
            }
            assert!(requests.try_recv().is_err());
        }
    }
}
