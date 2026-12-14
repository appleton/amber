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
use tauri::{
    AppHandle, LogicalPosition, LogicalSize, Manager, Webview, WebviewBuilder, WebviewUrl,
};
use tokio::sync::{oneshot, Mutex as AsyncMutex};
use tunnel::{Tunnel, Tunnels};
use uuid::Uuid;

pub const MENU_ID: &str = "camber-manage-hosts";
/// Sent to the main window by File > Manage Hosts…; it shows the Hosts page.
pub const OPEN_HOSTS_EVENT: &str = "camber:desktop-open-hosts";
pub fn is_remote(label: &str) -> bool {
    label.starts_with("remote-")
}

#[cfg(target_os = "macos")]
pub(crate) fn pane_origin(view: &Webview) -> Result<LogicalPosition<f64>, String> {
    if !is_remote(view.label()) {
        return Ok(LogicalPosition::new(0.0, 0.0));
    }
    let scale = view.window().scale_factor().map_err(|e| e.to_string())?;
    Ok(view
        .position()
        .map_err(|e| e.to_string())?
        .to_logical(scale))
}

#[derive(Default)]
pub struct State {
    panes: Mutex<HashMap<String, RegisteredPane>>,
    lifecycle: AsyncMutex<()>,
    pane_lifecycle: AsyncMutex<()>,
    tunnels: Tunnels,
    projects: project::Connections,
    homes: Mutex<HashMap<Uuid, SharedHomeDirectory>>,
}
struct RegisteredPane {
    state: Arc<AsyncMutex<RemotePane>>,
    acknowledgement: Option<tauri::ipc::Channel<Option<String>>>,
    sign_in_height: Option<tauri::ipc::Channel<(u32, bool)>>,
    _tunnel: Option<Arc<Tunnel>>,
}
impl Drop for RegisteredPane {
    fn drop(&mut self) {
        if let Some(ack) = self.acknowledgement.take() {
            let _ = ack.send(Some(
                "The remote pane closed before accepting the request".into(),
            ));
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

struct RemotePane {
    home: SharedHomeDirectory,
    profile: Profile,
    client: ClientOrigin,
    cookie: Option<String>,
    bridge: Option<Bridge>,
    failures: u32,
    revoked: bool,
    store_change_pending: bool,
    drops: imports::DropSelection,
    target: Option<PaneTarget>,
}

fn bound(window: &Webview) -> Result<Arc<AsyncMutex<RemotePane>>, String> {
    window.state::<State>().bound(window.label())
}

impl State {
    fn bound(&self, label: &str) -> Result<Arc<AsyncMutex<RemotePane>>, String> {
        self.panes
            .lock()
            .unwrap()
            .get(label)
            .map(|entry| entry.state.clone())
            .ok_or_else(|| "Remote conversation pane has expired".into())
    }

    async fn take_target(&self, label: &str) -> Result<Option<PaneTarget>, String> {
        let window = self.bound(label)?;
        let mut state = window.lock().await;
        let target = state.target.take();
        if target.is_none() {
            // A reload after delivery must never replay a first prompt. End the
            // outstanding parent request if the previous document lost its ACK.
            if let Some(ack) = self
                .panes
                .lock()
                .unwrap()
                .get_mut(label)
                .and_then(|entry| entry.acknowledgement.take())
            {
                let _ = ack.send(Some(
                    "The remote pane reloaded before acknowledging the request".into(),
                ));
            }
        }
        Ok(target)
    }

    // A main-document reload loses its JS controller. Retire children before
    // binding a fresh controller so they cannot cover the restored local pane.
    pub async fn close_panes(&self, main: &Webview) -> Result<(), String> {
        let _guard = self.pane_lifecycle.lock().await;
        for view in main.window().webviews() {
            if is_remote(view.label()) {
                view.close().map_err(|e| e.to_string())?;
            }
        }
        self.retire_panes();
        Ok(())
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

    pub fn retire_panes(&self) {
        self.panes.lock().unwrap().clear();
    }

    pub fn shutdown(&self) {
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
    if profile.ssh_target.is_some() {
        if let Some(existing) = profiles::list(app)?
            .into_iter()
            .find(|existing| same_setup(existing, &profile))
        {
            previous_token = profiles::get(app, &existing).ok();
            profile.id = existing.id;
            // The saved credential is bound to the stored literal URL.
            profile.url = existing.url;
            profile.store_id = existing.store_id;
            profile.last_connected = existing.last_connected;
            profile.color = existing.color;
        }
    }
    let (client, _tunnel) = registry.connection(&profile).await?;
    let already_paired = match &previous_token {
        Some(token) => client.session(token).await.is_ok(),
        None => false,
    };
    if !already_paired {
        let code = code.await?;
        let token = client.enroll(code.trim(), &device_name()).await?;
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
    let prefix = format!("remote-{id}-");
    registry
        .panes
        .lock()
        .unwrap()
        .retain(|label, _| !label.starts_with(&prefix));
    let mut result = Ok(());
    for window in app
        .webviews()
        .into_values()
        .filter(|w| w.label().starts_with(&prefix))
    {
        if let Err(e) = window.close() {
            result = Err(e.to_string());
        }
    }
    #[cfg(target_os = "macos")]
    if objc2::available!(macos = 14.0) {
        schedule_store_cleanup(&app, id);
    }
    result
}
// Keep only the UUID of explicitly forgotten stores. WebKit may still own
// the store after destroy() returns, including until this process exits.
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

#[derive(serde::Deserialize, serde::Serialize)]
#[serde(untagged)]
pub enum PaneTarget {
    AgentSettings(AgentSettingsTarget),
    Workspace(WorkspaceTarget),
}

#[derive(serde::Deserialize, serde::Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct AgentSettingsTarget {
    agent_settings: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    sign_in_agent: Option<String>,
}

impl PaneTarget {
    fn validate(&self) -> Result<(), String> {
        match self {
            Self::AgentSettings(target)
                if target.agent_settings
                    && target
                        .sign_in_agent
                        .as_ref()
                        .is_none_or(|name| !name.trim().is_empty()) =>
            {
                Ok(())
            }
            Self::AgentSettings(_) => Err("Invalid remote Agents settings target".into()),
            Self::Workspace(target) => target.validate(),
        }
    }
}

#[derive(serde::Deserialize, serde::Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct WorkspaceTarget {
    workspace_path: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    conversation_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    new_chat: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    first_prompt: Option<Value>,
}

impl WorkspaceTarget {
    fn validate(&self) -> Result<(), String> {
        if !std::path::Path::new(&self.workspace_path).is_absolute()
            || self.workspace_path.contains('\0')
        {
            return Err("Expected an absolute workspace path on the remote host".into());
        }
        if self.first_prompt.is_some() && self.conversation_id.is_none() {
            return Err("Remote first prompts require a conversation ID".into());
        }
        if let Some(id) = &self.conversation_id {
            if id.is_empty() || self.new_chat == Some(true) {
                return Err("Invalid remote conversation target".into());
            }
        }
        Ok(())
    }
}

#[tauri::command]
pub async fn take_remote_workspace_target(window: Webview) -> Result<Option<PaneTarget>, String> {
    window.state::<State>().take_target(window.label()).await
}

#[derive(serde::Deserialize)]
pub struct PaneBounds {
    x: f64,
    y: f64,
    width: f64,
    height: f64,
}

impl PaneBounds {
    fn rect(&self) -> tauri::Rect {
        tauri::Rect {
            position: LogicalPosition::new(self.x, self.y).into(),
            size: LogicalSize::new(self.width, self.height).into(),
        }
    }
}

fn require_main(view: &Webview) -> Result<(), String> {
    if view.label() != "main" {
        return Err("Only the main view can manage remote panes".into());
    }
    Ok(())
}

#[tauri::command]
pub async fn open_remote_pane(
    window: Webview,
    id: Uuid,
    pane_id: Uuid,
    target: PaneTarget,
    acknowledgement: tauri::ipc::Channel<Option<String>>,
    sign_in_height: tauri::ipc::Channel<(u32, bool)>,
    bounds: PaneBounds,
) -> Result<(), String> {
    require_main(&window)?;
    target.validate()?;
    let app = window.app_handle();
    let registry = app.state::<State>();
    let _pane_guard = registry.pane_lifecycle.lock().await;
    let _guard = registry.lifecycle.lock().await;
    let label = format!("remote-{id}-{pane_id}");
    if registry.panes.lock().unwrap().contains_key(&label) {
        return Err("Remote pane is already open".into());
    }
    let profile = profiles::list(app)?
        .into_iter()
        .find(|p| p.id == id)
        .ok_or("Unknown remote server")?;
    let (client, tunnel) = registry.connection(&profile).await?;
    if tunnel.is_some() {
        client.check_unauthenticated().await?;
    }
    let dev_url = app.config().build.dev_url.clone();
    let settings_catalog =
        matches!(&target, PaneTarget::AgentSettings(settings) if settings.sign_in_agent.is_none());
    let builder = WebviewBuilder::new(&label, WebviewUrl::App("index.html".into()))
        .transparent(settings_catalog)
        .on_navigation(move |url| crate::navigation::is_allowed_navigation(url, dev_url.as_ref()))
        .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny);
    #[cfg(target_os = "macos")]
    let builder = if objc2::available!(macos = 14.0) {
        builder.data_store_identifier(*id.as_bytes())
    } else {
        builder.incognito(true)
    };
    #[cfg(not(target_os = "macos"))]
    let builder = builder.data_directory(
        app.path()
            .app_local_data_dir()
            .map_err(|e| e.to_string())?
            .join("remote-stores")
            .join(id.to_string()),
    );
    let drops = imports::DropSelection::default();
    let sign_in_height =
        matches!(&target, PaneTarget::AgentSettings(settings) if settings.sign_in_agent.is_some())
            .then_some(sign_in_height);
    let home = registry
        .homes
        .lock()
        .unwrap()
        .entry(id)
        .or_default()
        .clone();
    let state = RemotePane::new(profile, client, drops.clone(), Some(target), home);
    registry.panes.lock().unwrap().insert(
        label.clone(),
        RegisteredPane {
            state: Arc::new(AsyncMutex::new(state)),
            _tunnel: tunnel,
            acknowledgement: Some(acknowledgement),
            sign_in_height,
        },
    );
    let rect = bounds.rect();
    let child = window
        .window()
        .add_child(builder, rect.position, rect.size)
        .map_err(|e| {
            registry.panes.lock().unwrap().remove(&label);
            e.to_string()
        })?;
    imports::watch(&child, drops);
    let _ = child.set_focus();
    Ok(())
}

#[tauri::command]
pub fn report_remote_sign_in_height(
    window: Webview,
    height: u32,
    expanded: bool,
) -> Result<(), String> {
    let registry = window.state::<State>();
    let entries = registry.panes.lock().unwrap();
    let channel = entries
        .get(window.label())
        .and_then(|pane| pane.sign_in_height.as_ref())
        .ok_or("Remote sign-in pane unavailable")?;
    channel.send((height, expanded)).map_err(|e| e.to_string())
}

#[tauri::command]
pub fn ack_remote_workspace_target(window: Webview, error: Option<String>) -> Result<(), String> {
    let registry = window.state::<State>();
    let mut entries = registry.panes.lock().unwrap();
    let ack = entries
        .get_mut(window.label())
        .and_then(|e| e.acknowledgement.take())
        .ok_or("Remote target expired")?;
    ack.send(error).map_err(|e| e.to_string())
}

#[tauri::command]
pub async fn close_remote_pane(window: Webview, id: Uuid, pane_id: Uuid) -> Result<(), String> {
    require_main(&window)?;
    let registry = window.state::<State>();
    let _guard = registry.lifecycle.lock().await;
    let label = format!("remote-{id}-{pane_id}");
    if let Some(child) = window.app_handle().get_webview(&label) {
        child.close().map_err(|e| e.to_string())?;
    }
    registry.panes.lock().unwrap().remove(&label);
    Ok(())
}

#[tauri::command]
pub fn set_remote_pane_bounds(
    window: Webview,
    id: Uuid,
    pane_id: Uuid,
    bounds: PaneBounds,
) -> Result<(), String> {
    require_main(&window)?;
    if let Some(child) = window
        .app_handle()
        .get_webview(&format!("remote-{id}-{pane_id}"))
    {
        child.set_bounds(bounds.rect()).map_err(|e| e.to_string())?;
    }
    Ok(())
}

impl RemotePane {
    fn new(
        profile: Profile,
        client: ClientOrigin,
        drops: imports::DropSelection,
        target: Option<PaneTarget>,
        home: SharedHomeDirectory,
    ) -> Self {
        Self {
            profile,
            client,
            drops,
            home,
            target,
            cookie: None,
            bridge: None,
            failures: 0,
            revoked: false,
            store_change_pending: false,
        }
    }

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
}
#[tauri::command]
pub async fn remote_home_directory(window: Webview) -> Result<String, String> {
    let state = bound(&window)?;
    let mut state = state.lock().await;
    let home = state.home.clone();
    let mut cached = home.lock().await;
    if let Some(entry) = cached.as_ref() {
        if entry.store_id == state.profile.store_id
            && entry.checked.elapsed() < Duration::from_secs(300)
        {
            return Ok(entry.path.clone());
        }
    }
    let cookie = state.cookie(window.app_handle()).await?;
    let me = match state.client.me(&cookie).await {
        Err(e) if e == "Server returned HTTP 401" => {
            state.cookie = None;
            let cookie = state.cookie(window.app_handle()).await?;
            state.client.me(&cookie).await?
        }
        result => result?,
    };
    let path = me["homeDirectory"]
        .as_str()
        .map(str::to_owned)
        .ok_or_else(|| "Server home directory unavailable".to_owned())?;
    *cached = Some(CachedHomeDirectory {
        path: path.clone(),
        store_id: state.profile.store_id.clone(),
        checked: Instant::now(),
    });
    Ok(path)
}

pub async fn attach(
    window: Webview,
    endpoint: Option<String>,
    channel: Option<tauri::ipc::JavaScriptChannelId>,
) -> Result<Value, Error> {
    let state = bound(&window).map_err(Error::transport)?;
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
    // The JS handshake reloads on store replacement. Fence even generic
    // requests from the old document until the new one binds its channel.
    state.store_change_pending = state
        .profile
        .store_id
        .as_deref()
        .is_some_and(|id| cap["storeId"] != id);
    if state.store_change_pending {
        state.target = None;
        let _ = ack_remote_workspace_target(
            window.clone(),
            Some("Remote conversation store changed".into()),
        );
    }
    state.failures = 0;
    let bridge = Bridge::start(window, ws, cap);
    let result = bridge.descriptor();
    state.bridge = Some(bridge);
    Ok(result)
}
fn expired() -> Error {
    Error::transport("Remote conversation pane has expired")
}
pub async fn ack(
    window: &Webview,
    endpoint: Option<String>,
    id: u64,
    applied: Option<usize>,
) -> Result<(), Error> {
    let state = bound(window).map_err(Error::transport)?;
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
}
pub async fn request(
    window: &Webview,
    endpoint: Option<String>,
    method: String,
    params: Value,
    notify: bool,
) -> Result<Value, Error> {
    let state = bound(window).map_err(Error::transport)?;
    let sender = {
        let mut state = state.lock().await;
        if state.store_change_pending {
            return Err(Error::transport("Remote conversation store changed"));
        }
        let bridge = state.bridge.as_ref().ok_or_else(expired)?;
        if method.starts_with("camber/primary/") || method.starts_with("camber/conversation/") {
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
    drop(state);
    bridge::call(sender, method, params, notify).await
}

// Enforce machine ownership at native dispatch, including direct invoke callers.
pub fn allowed_command(cmd: &str) -> bool {
    matches!(
        cmd,
        "helper_jsonrpc"
            | "helper_jsonrpc_notify"
            | "helper_jsonrpc_notification_batch_ack"
            | "helper_jsonrpc_notification_bridge_ready"
            | "save_remote_text_export"
            | "select_project_icon_file"
            | "read_clipboard_file_contents"
            | "take_dropped_file_contents"
            | "remote_home_directory"
            | "take_remote_workspace_target"
            | "ack_remote_workspace_target"
            | "report_remote_sign_in_height"
            | "cancel_clickable_notification"
            | "send_clickable_notification"
            | "show_confirm_dialog"
            | "prompt_save_file"
            | "show_error_dialog"
            | "show_native_menu"
            | "close_native_quota_popover"
            | "show_native_quota_popover"
            | "update_native_quota_popover"
            | "get_desktop_settings"
            | "get_system_accent_colors"
            | "get_desktop_window_corners"
            | "desktop_bundle_replaced"
            | "open_external_url"
            | "file_url_pasteboard_has_files"
            | "write_text_to_pasteboard"
            | "write_image_data_to_pasteboard"
    )
}

#[cfg(test)]
mod command_tests {
    #[test]
    fn remote_commands_require_explicit_access() {
        for cmd in [
            "future_command",
            "project_host_call",
            "transfer_git_workspace",
            "helper_logs",
            "list_remote_servers",
            "enroll_remote_server",
            "open_remote_pane",
            "close_remote_pane",
            "set_remote_pane_bounds",
            "remove_remote_server",
            "update_remote_server",
            "list_ssh_hosts",
            "start_remote_host_setup",
            "cancel_remote_host_setup",
            "run_remote_host_setup_fix",
            "install_staged_desktop_update",
            "restart_desktop",
            "bind_main_events",
            "get_image_file_data",
        ] {
            assert!(!super::allowed_command(cmd));
        }
        assert!(super::allowed_command("take_remote_workspace_target"));
        assert!(super::allowed_command("helper_jsonrpc"));
        assert!(super::allowed_command("select_project_icon_file"));
        assert!(super::allowed_command("prompt_save_file"));
        assert!(!super::allowed_command("complete_desktop_window_close"));
        assert!(!super::allowed_command("register_desktop_exit_handler"));
        assert!(!super::allowed_command("respond_to_desktop_exit"));
    }

    #[test]
    fn local_permissions_are_scoped_to_the_main_webview() {
        let local: serde_json::Value =
            serde_json::from_str(include_str!("../../capabilities/default.json")).unwrap();
        let remote: serde_json::Value =
            serde_json::from_str(include_str!("../../capabilities/remote.json")).unwrap();
        assert!(local.get("windows").is_none());
        assert_eq!(local["webviews"], serde_json::json!(["main"]));
        assert!(remote.get("windows").is_none());
        assert_eq!(remote["webviews"], serde_json::json!(["remote-*"]));
        for permission in remote["permissions"].as_array().unwrap() {
            assert!(!matches!(
                permission.as_str(),
                Some(
                    "core:default"
                        | "dialog:allow-open"
                        | "screenshots:default"
                        | "process:default"
                )
            ));
        }
    }

    #[tokio::test]
    async fn launch_targets_are_one_time_and_bound_to_individual_webviews() {
        use super::*;
        let registry = State::default();
        let profile: Profile = serde_json::from_value(json!({
            "id": Uuid::new_v4(), "name": "test", "url": "https://localhost",
        }))
        .unwrap();
        for (label, target) in [
            (
                "remote-test-1",
                json!({"workspacePath":"/test/one","conversationId":"chat","firstPrompt":{"text":"hello","content":[]}}),
            ),
            (
                "remote-test-2",
                json!({"workspacePath":"/test/two","newChat":true}),
            ),
            ("remote-test-3", Value::Null),
            ("remote-test-4", json!({"agentSettings":true})),
        ] {
            let window = RemotePane::new(
                profile.clone(),
                ClientOrigin::new(&profile.url, None).unwrap(),
                imports::DropSelection::default(),
                serde_json::from_value(target).unwrap(),
                SharedHomeDirectory::default(),
            );
            registry.panes.lock().unwrap().insert(
                label.into(),
                RegisteredPane {
                    state: Arc::new(AsyncMutex::new(window)),
                    _tunnel: None,
                    acknowledgement: None,
                    sign_in_height: None,
                },
            );
        }
        assert!(registry.take_target("main").await.is_err());
        assert!(registry
            .take_target("remote-test-3")
            .await
            .unwrap()
            .is_none());
        for (label, expected) in [
            ("remote-test-4", json!({"agentSettings":true})),
            (
                "remote-test-2",
                json!({"workspacePath":"/test/two","newChat":true}),
            ),
            (
                "remote-test-1",
                json!({"workspacePath":"/test/one","conversationId":"chat","firstPrompt":{"text":"hello","content":[]}}),
            ),
        ] {
            let target = registry.take_target(label).await.unwrap().unwrap();
            target.validate().unwrap();
            assert_eq!(serde_json::to_value(target).unwrap(), expected);
            assert!(registry.take_target(label).await.unwrap().is_none());
        }
    }

    #[test]
    fn agents_settings_targets_reject_workspace_fields() {
        use super::*;
        for target in [
            json!({"agentSettings":true,"workspacePath":"/test"}),
            json!({"agentSettings":true,"conversationId":"chat"}),
            json!({"agentSettings":true,"firstPrompt":{}}),
        ] {
            assert!(serde_json::from_value::<PaneTarget>(target).is_err());
        }
        let target: PaneTarget = serde_json::from_value(json!({"agentSettings":false})).unwrap();
        assert!(target.validate().is_err());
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
