mod bridge;
mod client;
pub mod export;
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
    time::Duration,
};
use tauri::{AppHandle, Manager, WebviewWindow, WebviewWindowBuilder, WindowEvent};
use tokio::sync::{oneshot, Mutex as AsyncMutex};
use tunnel::{Tunnel, Tunnels};
use uuid::Uuid;

pub const MENU_ID: &str = "camber-open-remote-server";
/// Sent to the main window by File > Open Remote Server…; it shows the Hosts page.
pub const OPEN_HOSTS_EVENT: &str = "camber:desktop-open-hosts";
pub fn is_remote(label: &str) -> bool {
    label.starts_with("remote-")
}

#[derive(Default)]
pub struct State {
    windows: Mutex<HashMap<String, RegisteredWindow>>,
    lifecycle: AsyncMutex<()>,
    tunnels: Tunnels,
    projects: project::Connections,
}
struct RegisteredWindow {
    state: Arc<AsyncMutex<Window>>,
    _tunnel: Option<Arc<Tunnel>>,
}
struct Window {
    profile: Profile,
    client: ClientOrigin,
    cookie: Option<String>,
    bridge: Option<Bridge>,
    failures: u32,
    revoked: bool,
    store_change_pending: bool,
    drops: imports::DropSelection,
    target: Option<WorkspaceTarget>,
}

fn bound(window: &WebviewWindow) -> Result<Arc<AsyncMutex<Window>>, String> {
    window.state::<State>().bound(window.label())
}

impl State {
    fn bound(&self, label: &str) -> Result<Arc<AsyncMutex<Window>>, String> {
        self.windows
            .lock()
            .unwrap()
            .get(label)
            .map(|entry| entry.state.clone())
            .ok_or_else(|| "Remote window has expired".into())
    }

    async fn take_target(&self, label: &str) -> Result<Option<WorkspaceTarget>, String> {
        let window = self.bound(label)?;
        let mut state = window.lock().await;
        Ok(state.target.take())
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
            previous_token = profiles::get(&existing).ok();
            profile.id = existing.id;
            // The Keychain account includes the stored literal URL.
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
        profiles::save(&profile, &token)?;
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
                Some(token) => profiles::save(&profile, &token)?,
                None => profiles::remove(&profile)?,
            }
        }
        return Err(error);
    }
    registry.projects.forget(profile.id);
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
        profiles::remove(&profiles[index])?;
        profiles.remove(index);
        Ok(())
    })?;
    registry.projects.forget(id);
    let prefix = format!("remote-{id}-");
    registry
        .windows
        .lock()
        .unwrap()
        .retain(|label, _| !label.starts_with(&prefix));
    let mut result = Ok(());
    for window in app
        .webview_windows()
        .into_values()
        .filter(|w| w.label().starts_with(&prefix))
    {
        if let Err(e) = window.destroy() {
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
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct WorkspaceTarget {
    workspace_path: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    conversation_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    new_chat: Option<bool>,
}

impl WorkspaceTarget {
    fn validate(&self) -> Result<(), String> {
        if !std::path::Path::new(&self.workspace_path).is_absolute()
            || self.workspace_path.contains('\0')
        {
            return Err("Expected an absolute workspace path on the remote host".into());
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
pub async fn take_remote_workspace_target(
    window: WebviewWindow,
) -> Result<Option<WorkspaceTarget>, String> {
    window.state::<State>().take_target(window.label()).await
}

#[tauri::command]
pub async fn open_remote_server(
    app: AppHandle,
    id: Uuid,
    target: Option<WorkspaceTarget>,
) -> Result<(), String> {
    if let Some(target) = &target {
        target.validate()?;
    }
    #[cfg(target_os = "macos")]
    if !objc2::available!(macos = 14.0) {
        return Err("Remote windows require macOS 14 for separate website data stores".into());
    }
    let registry = app.state::<State>();
    let _lock = registry.lifecycle.lock().await;
    // Stable ordinal per profile lets the window-state plugin restore geometry
    // without conflating two simultaneously open windows for the same server.
    let label = (1..)
        .map(|n| format!("remote-{id}-{n}"))
        .find(|label| !registry.windows.lock().unwrap().contains_key(label))
        .expect("unbounded window ordinal");
    let profile = profiles::list(&app)?
        .into_iter()
        .find(|p| p.id == id)
        .ok_or("Unknown remote server")?;
    let (client, tunnel) = registry.connection(&profile).await?;
    if tunnel.is_some() {
        client.check_unauthenticated().await?;
    }
    let title = format!("Amber — {} (connecting)", profile.name);
    let mut config = app
        .config()
        .app
        .windows
        .iter()
        .find(|w| w.label == "main")
        .ok_or("Missing window configuration")?
        .clone();
    config.label = label.clone();
    config.title = title;
    config.hidden_title = false;
    config.title_bar_style = tauri::TitleBarStyle::Visible;

    let dev_url = app.config().build.dev_url.clone();
    #[cfg(target_os = "macos")]
    {
        config.transparent = true;
        if crate::settings::read_settings(&app)
            .map(|s| s.window_vibrancy())
            .unwrap_or(true)
        {
            config.window_effects = Some(crate::navigation::vibrancy_effects_config());
        }
    }
    let builder = WebviewWindowBuilder::from_config(&app, &config)
        .map_err(|e| e.to_string())?
        .data_store_identifier(*id.as_bytes())
        .on_navigation(move |url| crate::navigation::is_allowed_navigation(url, dev_url.as_ref()))
        .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny);
    let drops = imports::DropSelection::default();
    let state = Arc::new(AsyncMutex::new(Window::new(
        profile,
        client,
        drops.clone(),
        target,
    )));
    registry.windows.lock().unwrap().insert(
        label.clone(),
        RegisteredWindow {
            state,
            _tunnel: tunnel,
        },
    );
    let win = builder.build().map_err(|e| {
        app.state::<State>().windows.lock().unwrap().remove(&label);
        e.to_string()
    })?;
    imports::watch(&win, drops);
    crate::window_state::save_on_bounds_changes(&win);
    let event_app = app.clone();
    win.on_window_event(move |event| {
        if matches!(event, WindowEvent::Destroyed) {
            event_app
                .state::<State>()
                .windows
                .lock()
                .unwrap()
                .remove(&label);
        }
    });
    Ok(())
}

impl Window {
    fn new(
        profile: Profile,
        client: ClientOrigin,
        drops: imports::DropSelection,
        target: Option<WorkspaceTarget>,
    ) -> Self {
        Self {
            profile,
            client,
            drops,
            target,
            cookie: None,
            bridge: None,
            failures: 0,
            revoked: false,
            store_change_pending: false,
        }
    }

    async fn cookie(&mut self) -> Result<String, String> {
        if let Some(cookie) = &self.cookie {
            return Ok(cookie.clone());
        }
        if self.revoked {
            return Err("Device credential rejected. Enrol this Mac again.".into());
        }
        let token = profiles::get(&self.profile)?;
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
    async fn connect(&mut self) -> Result<(client::Socket, Value), String> {
        let cookie = self.cookie().await?;
        match self.client.connect(&cookie).await {
            Err(e) if e == "Server returned HTTP 401" => {
                self.cookie = None;
                let cookie = self.cookie().await?;
                self.client.connect(&cookie).await
            }
            result => result,
        }
    }
}
#[tauri::command]
pub async fn remote_home_directory(window: WebviewWindow) -> Result<String, String> {
    let state = bound(&window)?;
    let mut state = state.lock().await;
    let home = async {
        let cookie = state.cookie().await?;
        let me = match state.client.me(&cookie).await {
            Err(e) if e == "Server returned HTTP 401" => {
                state.cookie = None;
                let cookie = state.cookie().await?;
                state.client.me(&cookie).await?
            }
            result => result?,
        };
        me["homeDirectory"]
            .as_str()
            .map(str::to_owned)
            .ok_or_else(|| "Server home directory unavailable".to_owned())
    }
    .await;
    if home.is_err() {
        let status = if state.revoked {
            "enrol again"
        } else {
            "disconnected"
        };
        let _ = window.set_title(&format!("Amber — {} ({status})", state.profile.name));
    }
    home
}

pub async fn attach(
    window: WebviewWindow,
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
            .send(Command::Bind(
                channel.channel_on(window.as_ref().clone()),
                ready,
            ))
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
    let name = state.profile.name.clone();
    let (ws, cap) = state.connect().await.map_err(|e| {
        state.failures = state.failures.saturating_add(1);
        let status = if state.revoked {
            "enrol again"
        } else {
            "disconnected"
        };
        let _ = window.set_title(&format!("Amber — {name} ({status})"));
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
    }
    state.failures = 0;
    let _ = window.set_title(&format!("Amber — {name} (connected)"));
    let bridge = Bridge::start(window, name, ws, cap);
    let result = bridge.descriptor();
    state.bridge = Some(bridge);
    Ok(result)
}
fn expired() -> Error {
    Error::transport("Remote conversation window has expired")
}
pub async fn ack(
    window: &WebviewWindow,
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
    window: &WebviewWindow,
    endpoint: Option<String>,
    method: String,
    params: Value,
    notify: bool,
) -> Result<Value, Error> {
    let state = bound(window).map_err(Error::transport)?;
    if !notify
        && matches!(
            method.as_str(),
            "camber/acpNav/getKeybindings" | "camber/acpNav/setKeybindings"
        )
    {
        // The desktop shortcut editor persists viewer preferences in the local
        // sidecar's settings repository. These methods accept no filesystem paths.
        return crate::helper::send_helper_request(window.app_handle(), &method, params).await;
    }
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
            | "cancel_clickable_notification"
            | "send_clickable_notification"
            | "show_confirm_dialog"
            | "prompt_save_file"
            | "complete_desktop_window_close"
            | "register_desktop_exit_handler"
            | "respond_to_desktop_exit"
            | "show_error_dialog"
            | "show_native_menu"
            | "close_native_quota_popover"
            | "show_native_quota_popover"
            | "update_native_quota_popover"
            | "open_changelog"
            | "open_third_party_licenses"
            | "get_desktop_settings"
            | "refresh_desktop_openers_cache"
            | "set_desktop_theme_preference"
            | "set_desktop_chat_preferences"
            | "set_desktop_code_preferences"
            | "set_desktop_use_neovim"
            | "set_desktop_cursor_blink"
            | "set_desktop_terminal_preferences"
            | "set_desktop_tool_activity"
            | "set_desktop_steer_with_enter"
            | "set_desktop_window_vibrancy"
            | "set_desktop_app_icon_variant"
            | "set_desktop_file_opener"
            | "set_navigation_menu_enabled"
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
            "helper_logs",
            "list_remote_servers",
            "enroll_remote_server",
            "open_remote_server",
            "remove_remote_server",
            "update_remote_server",
            "list_ssh_hosts",
            "start_remote_host_setup",
            "cancel_remote_host_setup",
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
        assert!(super::allowed_command("complete_desktop_window_close"));
        assert!(super::allowed_command("register_desktop_exit_handler"));
        assert!(super::allowed_command("respond_to_desktop_exit"));
    }

    #[tokio::test]
    async fn launch_targets_are_one_time_and_bound_to_individual_windows() {
        use super::*;
        let registry = State::default();
        let profile: Profile = serde_json::from_value(json!({
            "id": Uuid::new_v4(), "name": "test", "url": "https://localhost",
        }))
        .unwrap();
        for (label, target) in [
            (
                "remote-test-1",
                json!({"workspacePath":"/test/one","conversationId":"chat"}),
            ),
            (
                "remote-test-2",
                json!({"workspacePath":"/test/two","newChat":true}),
            ),
            ("remote-test-3", Value::Null),
        ] {
            let window = Window::new(
                profile.clone(),
                ClientOrigin::new(&profile.url, None).unwrap(),
                imports::DropSelection::default(),
                serde_json::from_value(target).unwrap(),
            );
            registry.windows.lock().unwrap().insert(
                label.into(),
                RegisteredWindow {
                    state: Arc::new(AsyncMutex::new(window)),
                    _tunnel: None,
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
            (
                "remote-test-2",
                json!({"workspacePath":"/test/two","newChat":true}),
            ),
            (
                "remote-test-1",
                json!({"workspacePath":"/test/one","conversationId":"chat"}),
            ),
        ] {
            let target = registry.take_target(label).await.unwrap().unwrap();
            target.validate().unwrap();
            assert_eq!(serde_json::to_value(target).unwrap(), expected);
            assert!(registry.take_target(label).await.unwrap().is_none());
        }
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
