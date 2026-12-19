mod bridge;
mod client;
pub mod export;
pub(crate) mod git_transfer;
pub mod imports;
mod profiles;
pub(crate) mod project;
pub(crate) mod ssh_setup;
mod tunnel;

use crate::helper::HelperJsonRpcError as Error;
use bridge::{Bridge, Command};
use client::ClientOrigin;
use profiles::{Profile, Transport};
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    future::Future,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tauri::{AppHandle, Manager, Webview};
use tokio::sync::{oneshot, watch, Mutex as AsyncMutex};
use tunnel::{Tunnel, Tunnels};
use uuid::Uuid;

pub const MENU_ID: &str = "camber-manage-hosts";
/// Sent to the main window by File > Manage Hosts…; it shows the Hosts page.
pub const OPEN_HOSTS_EVENT: &str = "camber:desktop-open-hosts";

#[derive(Clone, Copy, Debug, Eq, Hash, PartialEq, serde::Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct RemoteSessionId {
    id: Uuid,
    pane_id: Uuid,
}

#[derive(Default)]
pub struct State {
    sessions: Mutex<Sessions>,
    lifecycle: AsyncMutex<()>,
    tunnels: Tunnels,
    projects: project::Connections,
    homes: Mutex<HashMap<Uuid, SharedHomeDirectory>>,
    drops: imports::DropSelection,
}

#[derive(Default)]
struct Sessions {
    closed: bool,
    active: HashMap<RemoteSessionId, RegisteredSession>,
}

struct RegisteredSession {
    connection: Arc<AsyncMutex<RemoteConnection>>,
    opened: Instant,
    retired: watch::Sender<()>,
    _tunnel: Option<Arc<Tunnel>>,
}

struct Session {
    connection: Arc<AsyncMutex<RemoteConnection>>,
    retired: watch::Receiver<()>,
}

impl Session {
    async fn run<T>(
        mut self,
        operation: impl AsyncFnOnce(Arc<AsyncMutex<RemoteConnection>>) -> Result<T, Error>,
    ) -> Result<T, Error> {
        tokio::select! {
            biased;
            _ = self.retired.changed() => Err(expired()),
            result = operation(self.connection) => result,
        }
    }
}

#[derive(Clone)]
struct CachedHomeDirectory {
    path: String,
    store_id: Option<String>,
    checked: Instant,
}
type SharedHomeDirectory = Arc<AsyncMutex<Option<CachedHomeDirectory>>>;

struct RemoteConnection {
    home: SharedHomeDirectory,
    profile: Profile,
    client: ClientOrigin,
    cookie: Option<String>,
    bridge: Option<Bridge>,
    failures: u32,
    revoked: bool,
    store_change_pending: bool,
}

fn bound(window: &Webview, id: RemoteSessionId) -> Result<Session, String> {
    require_main(window)?;
    window.state::<State>().bound(id)
}

pub(crate) fn require_session(window: &Webview, id: RemoteSessionId) -> Result<(), String> {
    bound(window, id).map(|_| ())
}

impl State {
    pub fn watch_drops(&self, main: &tauri::WebviewWindow) {
        imports::watch(main, self.drops.clone());
    }

    fn take_drop(&self, id: RemoteSessionId) -> Result<Vec<std::path::PathBuf>, String> {
        let sessions = self.sessions.lock().unwrap();
        let session = sessions.active.get(&id).ok_or_else(expired_message)?;
        let mut selection = self.drops.lock().unwrap();
        if selection
            .as_ref()
            .is_some_and(|(dropped, _)| *dropped >= session.opened)
        {
            return Ok(selection.take().unwrap().1);
        }
        Err("No file drop is available for this remote session".into())
    }

    fn bound(&self, id: RemoteSessionId) -> Result<Session, String> {
        self.sessions
            .lock()
            .unwrap()
            .active
            .get(&id)
            .map(|entry| Session {
                connection: entry.connection.clone(),
                retired: entry.retired.subscribe(),
            })
            .ok_or_else(expired_message)
    }

    // Enrolling the same SSH target preserves its ID and mounted panes. Refresh
    // their authentication only after both profile and credential were saved.
    async fn refresh_session_auth(&self, profile: &Profile, client: &ClientOrigin) {
        let connections: Vec<_> = self
            .sessions
            .lock()
            .unwrap()
            .active
            .iter()
            .filter(|(key, _)| key.id == profile.id)
            .map(|(_, session)| session.connection.clone())
            .collect();
        for connection in connections {
            let mut state = connection.lock().await;
            state.client = client.clone();
            // A mounted runtime must still observe a store change on reconnect.
            // Only binding the replacement endpoint can advance its pin.
            let bound_store = state.profile.store_id.clone();
            state.profile = profile.clone();
            state.profile.store_id = bound_store;
            if state.profile.store_id != profile.store_id {
                state.store_change_pending = true;
            }
            state.cookie = None;
            state.revoked = false;
            state.failures = 0;
            state.home = self
                .homes
                .lock()
                .unwrap()
                .entry(profile.id)
                .or_default()
                .clone();
        }
    }

    // A main-document reload loses its session controllers and channels.
    pub async fn reset_sessions(&self) {
        let _guard = self.lifecycle.lock().await;
        self.sessions.lock().unwrap().active.clear();
        self.drops.lock().unwrap().take();
    }

    async fn connection(
        &self,
        profile: &Profile,
    ) -> Result<(ClientOrigin, Option<Arc<Tunnel>>), String> {
        if profile.transport == Transport::Ssh {
            let target = profile
                .ssh_target
                .as_deref()
                .ok_or("SSH tunnel profile is missing its SSH host")?;
            let ca = profile
                .ca_pem
                .as_deref()
                .ok_or("SSH tunnel profile is missing its private CA")?;
            let tunnel = self.tunnels.acquire(profile.id, target)?;
            let route = tunnel.route();
            let client = ClientOrigin::tunneled(&profile.url, ca, route.clone())?;
            route.address().await?;
            return Ok((client, Some(tunnel)));
        }
        Ok((
            ClientOrigin::new(&profile.url, profile.ca_pem.as_deref())?,
            None,
        ))
    }

    pub fn retire_sessions(&self) {
        let mut sessions = self.sessions.lock().unwrap();
        sessions.closed = true;
        sessions.active.clear();
        self.drops.lock().unwrap().take();
    }

    pub fn shutdown(&self) {
        self.retire_sessions();
        self.tunnels.shutdown();
    }
}

#[tauri::command]
pub fn list_remote_servers(app: AppHandle) -> Result<Vec<Profile>, String> {
    profiles::list(&app)
}
fn device_name() -> String {
    #[cfg(unix)]
    {
        let mut bytes = [0u8; 256];
        // gethostname writes at most the supplied length and may omit the NUL.
        if unsafe { libc::gethostname(bytes.as_mut_ptr().cast(), bytes.len()) } == 0 {
            let end = bytes
                .iter()
                .position(|byte| *byte == 0)
                .unwrap_or(bytes.len());
            if let Ok(host) = std::str::from_utf8(&bytes[..end]) {
                if !host.is_empty() && host.len() <= 230 {
                    return format!("Amber Desktop ({host})");
                }
            }
        }
    }
    "Amber Desktop".into()
}

#[tauri::command]
pub async fn enroll_remote_server(
    app: AppHandle,
    name: String,
    url: String,
    code: String,
    ca_pem: Option<String>,
) -> Result<Profile, String> {
    let profile = Profile {
        id: Uuid::new_v4(),
        name,
        url,
        transport: Transport::Tailscale,
        ca_pem,
        store_id: None,
        last_connected: None,
        icon: None,
        color: None,
        ssh_target: None,
    };
    enroll_profile(&app, profile, async { Ok(code) })
        .await
        .map(|(profile, _)| profile)
}

// Delay requesting a one-use code until we know an SSH setup needs one.
async fn enroll_profile(
    app: &AppHandle,
    mut profile: Profile,
    code: impl Future<Output = Result<String, String>>,
) -> Result<(Profile, bool), String> {
    profile.name = profiles::validate_name(&profile.name)?.to_owned();
    let registry = app.state::<State>();
    let _lock = registry.lifecycle.lock().await;
    let mut previous_token = None;
    let mut ca_changed = false;
    if profile.ssh_target.is_some() {
        if let Some(existing) = profiles::list(app)?
            .into_iter()
            .find(|existing| same_setup(existing, &profile))
        {
            previous_token = profiles::get(app, &existing).ok();
            ca_changed = existing.ca_pem != profile.ca_pem;
            profile.id = existing.id;
            // The saved credential is bound to the stored literal URL.
            profile.url = existing.url;
            profile.store_id = existing.store_id;
            profile.last_connected = existing.last_connected;
            profile.color = existing.color;
        }
    }
    let (client, _tunnel) = registry.connection(&profile).await?;
    let session = match &previous_token {
        Some(token) => client.session(token).await.ok(),
        None => None,
    };
    let already_paired = session.is_some();
    let previous_store = profile.store_id.clone();
    if let Some(cookie) = session {
        if previous_store.is_some() {
            profile.store_id = Some(client.store_id(&cookie).await?);
        }
    } else {
        let code = code.await?;
        let token = client.enroll(code.trim(), &device_name()).await?;
        if previous_store.is_some() {
            let cookie = client.session(&token).await?;
            profile.store_id = Some(client.store_id(&cookie).await?);
        }
        profiles::save(app, &profile, &token)?;
    }
    if let Err(error) = profiles::update(app, |profiles| {
        if let Some(existing) = profiles.iter_mut().find(|p| p.id == profile.id) {
            *existing = profile.clone();
        } else {
            profiles.push(profile.clone());
        }
        Ok(())
    }) {
        if !already_paired {
            match previous_token {
                Some(token) => profiles::save(app, &profile, &token)?,
                None => profiles::remove(app, &profile)?,
            }
        }
        return Err(error);
    }
    registry.projects.forget(profile.id);
    registry.homes.lock().unwrap().remove(&profile.id);
    if !already_paired || ca_changed || previous_store != profile.store_id {
        registry.refresh_session_auth(&profile, &client).await;
    }
    Ok((profile, already_paired))
}

fn same_setup(existing: &Profile, profile: &Profile) -> bool {
    existing.transport == profile.transport
        && match profile.transport {
            Transport::Ssh => existing.ssh_target == profile.ssh_target,
            Transport::Tailscale => same_origin(&existing.url, &profile.url),
        }
}

fn same_origin(left: &str, right: &str) -> bool {
    match (reqwest::Url::parse(left), reqwest::Url::parse(right)) {
        (Ok(left), Ok(right)) => left == right,
        _ => false,
    }
}
/// Saves the user-editable parts of a host: its display name and appearance.
/// The URL and credentials are fixed at enrolment.
#[tauri::command]
pub async fn update_remote_server(
    app: AppHandle,
    id: Uuid,
    name: String,
    icon: Option<String>,
    color: Option<String>,
) -> Result<Profile, String> {
    let name = profiles::validate_name(&name)?.to_owned();
    let icon = profiles::validate_icon(icon)?;
    let color = profiles::validate_color(color)?;
    let registry = app.state::<State>();
    let _lock = registry.lifecycle.lock().await;
    let mut updated = None;
    profiles::update(&app, |profiles| {
        let profile = profiles
            .iter_mut()
            .find(|p| p.id == id)
            .ok_or("Unknown server")?;
        profile.name = name;
        profile.icon = icon;
        profile.color = color;
        updated = Some(profile.clone());
        Ok(())
    })?;
    updated.ok_or_else(|| "Unknown server".into())
}
#[tauri::command]
pub async fn remove_remote_server(app: AppHandle, id: Uuid) -> Result<(), String> {
    let registry = app.state::<State>();
    let _lock = registry.lifecycle.lock().await;
    profiles::update(&app, |profiles| {
        let index = profiles
            .iter()
            .position(|p| p.id == id)
            .ok_or("Unknown server")?;
        profiles::remove(&app, &profiles[index])?;
        profiles.remove(index);
        Ok(())
    })?;
    registry.projects.forget(id);
    registry.homes.lock().unwrap().remove(&id);
    registry
        .sessions
        .lock()
        .unwrap()
        .active
        .retain(|key, _| key.id != id);
    #[cfg(target_os = "macos")]
    if objc2::available!(macos = 14.0) {
        schedule_store_cleanup(&app, id);
    }
    Ok(())
}
// Clean up stores created by older versions that used separate webviews.
// Persist the UUID so cleanup can be retried if WebKit still owns the store.
#[cfg(target_os = "macos")]
fn cleanup_dir(app: &AppHandle) -> Option<std::path::PathBuf> {
    Some(
        app.path()
            .app_config_dir()
            .ok()?
            .join("forgotten-webview-stores"),
    )
}

#[cfg(target_os = "macos")]
fn schedule_store_cleanup(app: &AppHandle, id: Uuid) {
    if let Some(dir) = cleanup_dir(app) {
        if std::fs::create_dir_all(&dir).is_ok() {
            let _ = std::fs::File::create_new(dir.join(id.to_string()));
        }
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move { clean_store(&app, id).await });
}

#[cfg(target_os = "macos")]
async fn clean_store(app: &AppHandle, id: Uuid) {
    let Ok(stores) = app.fetch_data_store_identifiers().await else {
        return;
    };
    if stores.contains(id.as_bytes()) && app.remove_data_store(*id.as_bytes()).await.is_err() {
        return;
    }
    if let Some(dir) = cleanup_dir(app) {
        let _ = std::fs::remove_file(dir.join(id.to_string()));
    }
}

#[cfg(target_os = "macos")]
pub fn retry_store_cleanup(app: &AppHandle) {
    if !objc2::available!(macos = 14.0) {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let Some(dir) = cleanup_dir(&app) else { return };
        let Ok(entries) = std::fs::read_dir(dir) else {
            return;
        };
        let Ok(active) = profiles::list(&app) else {
            return;
        };
        for entry in entries.flatten() {
            if let Ok(id) = Uuid::parse_str(&entry.file_name().to_string_lossy()) {
                if !active.iter().any(|profile| profile.id == id) {
                    clean_store(&app, id).await;
                }
            }
        }
    });
}

fn require_main(view: &Webview) -> Result<(), String> {
    if view.label() != "main" {
        return Err("Only the main view can use remote sessions".into());
    }
    Ok(())
}

#[tauri::command]
pub async fn open_remote_session(
    window: Webview,
    id: Uuid,
    pane_id: Uuid,
) -> Result<String, String> {
    require_main(&window)?;
    let app = window.app_handle();
    let registry = app.state::<State>();
    let _guard = registry.lifecycle.lock().await;
    let key = RemoteSessionId { id, pane_id };
    {
        let sessions = registry.sessions.lock().unwrap();
        if sessions.closed {
            return Err(expired_message());
        }
        if sessions.active.contains_key(&key) {
            return Err("Remote session is already open".into());
        }
    }
    let profile = profiles::list(app)?
        .into_iter()
        .find(|p| p.id == id)
        .ok_or("Unknown remote server")?;
    let (client, tunnel) = registry.connection(&profile).await?;
    if tunnel.is_some() {
        client.check_unauthenticated().await?;
    }
    let home = registry
        .homes
        .lock()
        .unwrap()
        .entry(id)
        .or_default()
        .clone();
    let mut connection = RemoteConnection {
        home,
        profile,
        client,
        cookie: None,
        bridge: None,
        failures: 0,
        revoked: false,
        store_change_pending: false,
    };
    let path = connection.home_directory(app).await?;
    let mut sessions = registry.sessions.lock().unwrap();
    if sessions.closed {
        return Err(expired_message());
    }
    sessions.active.insert(
        key,
        RegisteredSession {
            connection: Arc::new(AsyncMutex::new(connection)),
            opened: Instant::now(),
            retired: watch::channel(()).0,
            _tunnel: tunnel,
        },
    );
    Ok(path)
}

#[tauri::command]
pub async fn close_remote_session(window: Webview, id: Uuid, pane_id: Uuid) -> Result<(), String> {
    require_main(&window)?;
    let registry = window.state::<State>();
    let _guard = registry.lifecycle.lock().await;
    registry
        .sessions
        .lock()
        .unwrap()
        .active
        .remove(&RemoteSessionId { id, pane_id });
    Ok(())
}

impl RemoteConnection {
    async fn cookie(&mut self, app: &AppHandle) -> Result<String, String> {
        if let Some(cookie) = &self.cookie {
            return Ok(cookie.clone());
        }
        if self.revoked {
            return Err("Device credential rejected. Enrol this Mac again.".into());
        }
        let token = profiles::get(app, &self.profile)?;
        let cookie = match self.client.session(&token).await {
            Err(e) if e == "Server returned HTTP 401" => {
                self.revoked = true;
                return Err("Device credential rejected. Enrol this Mac again.".into());
            }
            result => result?,
        };
        self.cookie = Some(cookie.clone());
        Ok(cookie)
    }
    async fn connect(&mut self, app: &AppHandle) -> Result<(client::Socket, Value), String> {
        let cookie = self.cookie(app).await?;
        match self.client.connect(&cookie).await {
            Err(e) if e == "Server returned HTTP 401" => {
                self.cookie = None;
                let cookie = self.cookie(app).await?;
                self.client.connect(&cookie).await
            }
            result => result,
        }
    }

    async fn home_directory(&mut self, app: &AppHandle) -> Result<String, String> {
        let home = self.home.clone();
        let mut cached = home.lock().await;
        if let Some(entry) = cached.as_ref() {
            if entry.store_id == self.profile.store_id
                && entry.checked.elapsed() < Duration::from_secs(300)
            {
                return Ok(entry.path.clone());
            }
        }
        let cookie = self.cookie(app).await?;
        let me = match self.client.me(&cookie).await {
            Err(e) if e == "Server returned HTTP 401" => {
                self.cookie = None;
                let cookie = self.cookie(app).await?;
                self.client.me(&cookie).await?
            }
            result => result?,
        };
        let path = me["homeDirectory"]
            .as_str()
            .map(str::to_owned)
            .ok_or_else(|| "Server home directory unavailable".to_owned())?;
        *cached = Some(CachedHomeDirectory {
            path: path.clone(),
            store_id: self.profile.store_id.clone(),
            checked: Instant::now(),
        });
        Ok(path)
    }
}

pub async fn attach(
    window: Webview,
    session: RemoteSessionId,
    endpoint: Option<String>,
    channel: Option<tauri::ipc::JavaScriptChannelId>,
) -> Result<Value, Error> {
    bound(&window, session)
        .map_err(Error::transport)?
        .run(async move |state| {
            let mut state = state.lock().await;
            if let Some(channel) = channel {
                let bridge = state
                    .bridge
                    .as_ref()
                    .filter(|b| Some(&b.endpoint) == endpoint.as_ref())
                    .ok_or_else(expired)?;
                let (ready, rx) = oneshot::channel();
                bridge
                    .sender
                    .send(Command::Bind(channel.channel_on(window.clone()), ready))
                    .await
                    .map_err(|_| expired())?;
                rx.await.map_err(|_| expired())?;
                let descriptor = bridge.descriptor();
                state.profile.store_id = descriptor["capability"]["storeId"]
                    .as_str()
                    .map(str::to_owned);
                state.store_change_pending = false;
                return Ok(descriptor);
            }
            state.bridge = None;
            if state.failures > 0 {
                tokio::time::sleep(Duration::from_millis(500u64 << state.failures.min(5))).await;
            }
            let (ws, cap) = state.connect(window.app_handle()).await.map_err(|e| {
                state.failures = state.failures.saturating_add(1);
                Error::transport(e)
            })?;
            profiles::update(window.app_handle(), |profiles| {
                let profile = profiles
                    .iter_mut()
                    .find(|p| p.id == state.profile.id)
                    .ok_or("Remote server removed")?;
                profile.store_id = cap["storeId"].as_str().map(str::to_owned);
                profile.last_connected = Some(chrono::Utc::now().to_rfc3339());
                Ok(())
            })
            .map_err(Error::transport)?;
            // Fence generic requests until the client accepts the new store by
            // binding this endpoint.
            state.store_change_pending = state
                .profile
                .store_id
                .as_deref()
                .is_some_and(|id| cap["storeId"] != id);
            state.failures = 0;
            let bridge = Bridge::start(window, ws, cap);
            let result = bridge.descriptor();
            state.bridge = Some(bridge);
            Ok(result)
        })
        .await
}

fn expired_message() -> String {
    "Remote session has expired".into()
}

fn expired() -> Error {
    Error::transport(expired_message())
}
pub async fn ack(
    window: &Webview,
    session: RemoteSessionId,
    endpoint: Option<String>,
    id: u64,
    applied: Option<usize>,
) -> Result<(), Error> {
    bound(window, session)
        .map_err(Error::transport)?
        .run(async move |state| {
            let state = state.lock().await;
            let bridge = state
                .bridge
                .as_ref()
                .filter(|b| Some(&b.endpoint) == endpoint.as_ref())
                .ok_or_else(expired)?;
            bridge
                .sender
                .send(Command::Ack(id, applied.unwrap_or(0)))
                .await
                .map_err(|_| expired())
        })
        .await
}
pub async fn request(
    window: &Webview,
    session: RemoteSessionId,
    endpoint: Option<String>,
    method: String,
    params: Value,
    notify: bool,
) -> Result<Value, Error> {
    bound(window, session)
        .map_err(Error::transport)?
        .run(async move |state| {
            let sender = {
                let mut state = state.lock().await;
                if state.store_change_pending {
                    return Err(Error::transport("Remote conversation store changed"));
                }
                let bridge = state.bridge.as_ref().ok_or_else(expired)?;
                if endpoint
                    .as_ref()
                    .is_some_and(|endpoint| endpoint != &bridge.endpoint)
                {
                    return Err(expired());
                }
                if method.starts_with("camber/primary/")
                    || method.starts_with("camber/conversation/")
                {
                    if notify || Some(&bridge.endpoint) != endpoint.as_ref() {
                        return Err(expired());
                    }
                    if method == "camber/primary/detach" {
                        state.bridge = None;
                        return Ok(json!(null));
                    }
                    if method.starts_with("camber/primary/") {
                        return Err(Error::method_not_found());
                    }
                }
                bridge.sender.clone()
            };
            let params = project::with_branch_prefix(window.app_handle(), &method, params).await?;
            bridge::call(sender, method, params, notify).await
        })
        .await
}

// The shared view is trusted to select the destination. Reject scoped calls
// to local-only commands before Tauri can discard unknown arguments.
pub(crate) fn check_invoke_scope(
    label: &str,
    command: &str,
    payload: &tauri::ipc::InvokeBody,
) -> Result<(), &'static str> {
    if let tauri::ipc::InvokeBody::Json(payload) = payload {
        if let Some(scope) = payload.get("remoteSession") {
            if !matches!(
                command,
                "helper_jsonrpc"
                    | "helper_jsonrpc_notify"
                    | "helper_jsonrpc_notification_batch_ack"
                    | "helper_jsonrpc_notification_bridge_ready"
                    | "read_clipboard_file_contents"
                    | "take_dropped_file_contents"
                    | "file_url_pasteboard_has_files"
                    | "select_project_icon_file"
                    | "show_native_menu"
                    | "save_remote_text_export"
            ) {
                return Err("This command does not accept a remote session");
            }
            if scope.is_null() {
                return Err("Invalid remote session");
            }
        }
    }
    if label != "main"
        && matches!(
            command,
            "list_assistant_terminals"
                | "create_assistant_terminal"
                | "write_assistant_terminal"
                | "clear_assistant_terminal"
                | "resize_assistant_terminal"
                | "delete_assistant_terminal"
                | "close_assistant_terminals_for_worktree"
                | "close_assistant_terminals_for_project"
        )
    {
        return Err("Only the main view can use local terminals");
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn register(state: &State, key: RemoteSessionId) {
        let profile: Profile = serde_json::from_value(json!({
            "id": key.id, "name": "test", "url": "https://localhost",
        }))
        .unwrap();
        let connection = RemoteConnection {
            home: SharedHomeDirectory::default(),
            client: ClientOrigin::new(&profile.url, None).unwrap(),
            profile,
            cookie: None,
            bridge: None,
            failures: 0,
            revoked: false,
            store_change_pending: false,
        };
        state.sessions.lock().unwrap().active.insert(
            key,
            RegisteredSession {
                connection: Arc::new(AsyncMutex::new(connection)),
                opened: Instant::now(),
                retired: watch::channel(()).0,
                _tunnel: None,
            },
        );
    }

    #[tokio::test]
    async fn re_enrollment_refreshes_only_the_matching_hosts_mounted_panes() {
        let state = State::default();
        let first = RemoteSessionId {
            id: Uuid::new_v4(),
            pane_id: Uuid::new_v4(),
        };
        let second = RemoteSessionId {
            pane_id: Uuid::new_v4(),
            ..first
        };
        let other = RemoteSessionId {
            id: Uuid::new_v4(),
            ..first
        };
        for key in [first, second, other] {
            register(&state, key);
            let session = state.bound(key).unwrap();
            let mut connection = session.connection.lock().await;
            connection.revoked = true;
            connection.failures = 3;
        }
        let mut profile = state
            .bound(first)
            .unwrap()
            .connection
            .lock()
            .await
            .profile
            .clone();
        let client = ClientOrigin::new(&profile.url, None).unwrap();
        let bound_store = profile.store_id.clone();
        profile.store_id = Some(Uuid::new_v4().to_string());
        state.refresh_session_auth(&profile, &client).await;
        for key in [first, second] {
            let session = state.bound(key).unwrap();
            let connection = session.connection.lock().await;
            assert!(!connection.revoked);
            assert_eq!(connection.failures, 0);
            assert!(connection.store_change_pending);
            assert_eq!(connection.profile.store_id, bound_store);
        }
        assert!(state.bound(other).unwrap().connection.lock().await.revoked);
    }

    #[tokio::test]
    async fn closing_a_session_cancels_its_work_and_leaves_other_connections_live() {
        let registry = State::default();
        let first = RemoteSessionId {
            id: Uuid::new_v4(),
            pane_id: Uuid::new_v4(),
        };
        let same_host = RemoteSessionId {
            pane_id: Uuid::new_v4(),
            ..first
        };
        let same_pane = RemoteSessionId {
            id: Uuid::new_v4(),
            ..first
        };
        for key in [first, same_host, same_pane] {
            register(&registry, key);
        }
        let session = registry.bound(first).unwrap();
        session.connection.lock().await.cookie = Some("first-cookie".into());
        let (started, running) = oneshot::channel();
        let task = tokio::spawn(session.run(async move |_| {
            started.send(()).unwrap();
            std::future::pending::<Result<(), Error>>().await
        }));
        running.await.unwrap();
        registry.sessions.lock().unwrap().active.remove(&first);
        assert!(registry.bound(first).is_err());
        assert!(task.await.unwrap().is_err());

        register(&registry, first);
        for key in [first, same_host, same_pane] {
            let connection = registry.bound(key).unwrap().connection;
            let connection = connection.lock().await;
            assert_eq!(connection.profile.id, key.id);
            assert!(connection.cookie.is_none());
        }
        let old_session = registry.bound(same_host).unwrap();
        registry.reset_sessions().await;
        assert!(registry.bound(same_host).is_err());
        assert!(old_session.run(async |_| Ok(())).await.is_err());
    }

    #[test]
    fn a_native_drop_is_consumed_once_and_only_by_a_session_open_at_the_time() {
        let registry = State::default();
        let first = RemoteSessionId {
            id: Uuid::new_v4(),
            pane_id: Uuid::new_v4(),
        };
        let second = RemoteSessionId {
            pane_id: Uuid::new_v4(),
            ..first
        };
        register(&registry, first);
        register(&registry, second);
        let path = std::path::PathBuf::from("/test/selected.png");
        let opened = registry.sessions.lock().unwrap().active[&second].opened;
        *registry.drops.lock().unwrap() = Some((opened, vec![path.clone()]));
        assert_eq!(registry.take_drop(first).unwrap(), vec![path.clone()]);
        assert!(registry.take_drop(second).is_err());

        *registry.drops.lock().unwrap() = Some((opened - Duration::from_secs(1), vec![path]));
        assert!(registry.take_drop(second).is_err());
        registry.retire_sessions();
        assert!(registry.drops.lock().unwrap().is_none());
    }

    #[test]
    fn scoped_invokes_cannot_reach_local_terminals_or_fall_back_from_null() {
        use tauri::ipc::InvokeBody;
        let payload = InvokeBody::Json(json!({
            "remoteSession": {"id": Uuid::new_v4(), "paneId": Uuid::new_v4()}
        }));
        let empty = InvokeBody::default();
        for command in [
            "helper_jsonrpc",
            "helper_jsonrpc_notify",
            "helper_jsonrpc_notification_bridge_ready",
            "helper_jsonrpc_notification_batch_ack",
        ] {
            assert!(check_invoke_scope("main", command, &empty).is_ok());
            assert!(check_invoke_scope("main", command, &payload).is_ok());
            assert!(check_invoke_scope(
                "main",
                command,
                &InvokeBody::Json(json!({"remoteSession": null})),
            )
            .is_err());
        }

        assert!(check_invoke_scope("main", "create_assistant_terminal", &empty).is_ok());
        assert!(check_invoke_scope("main", "create_assistant_terminal", &payload).is_err());
        assert!(check_invoke_scope("main", "paste_files_into_directory", &payload).is_err());
        assert!(check_invoke_scope("changelog", "create_assistant_terminal", &empty).is_err());
    }

    #[test]
    fn setup_can_reuse_a_manually_enrolled_origin() {
        assert!(super::same_origin(
            "https://HOST.tailnet.ts.net:8737/",
            "https://host.tailnet.ts.net:8737",
        ));
        assert!(!super::same_origin(
            "https://host.tailnet.ts.net",
            "https://host.tailnet.ts.net:8737",
        ));
    }

    #[test]
    fn tunnel_enrolment_matches_target_and_transport_instead_of_shared_origin() {
        use super::{same_setup, tunnel::LOOPBACK_ORIGIN, Profile, Transport};
        let host = Profile {
            id: uuid::Uuid::new_v4(),
            name: "Test".into(),
            url: LOOPBACK_ORIGIN.into(),
            transport: Transport::Ssh,
            ca_pem: None,
            store_id: None,
            last_connected: None,
            icon: None,
            color: None,
            ssh_target: Some("build".into()),
        };
        let mut existing = host.clone();
        assert!(same_setup(&existing, &host));
        existing.ssh_target = Some("other".into());
        assert!(!same_setup(&existing, &host));
        existing.ssh_target = host.ssh_target.clone();
        existing.transport = Transport::Tailscale;
        assert!(!same_setup(&existing, &host));
        assert!(!same_setup(&host, &existing));
    }
}
