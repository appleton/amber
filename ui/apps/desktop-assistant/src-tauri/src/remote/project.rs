use super::{
    bridge,
    client::{ClientOrigin, Socket},
    profiles,
    tunnel::Tunnel,
    State,
};
use crate::helper::{send_helper_request, HelperJsonRpcError as Error};
use serde_json::Value;
use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::Duration,
};
use tauri::{AppHandle, Manager, Webview};
use tokio::sync::{mpsc, Mutex as AsyncMutex};
use uuid::Uuid;

struct Connection {
    store: String,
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
        "camber/acpNav/list"
        | "camber/acpNav/workspaceRevision"
        | "camber/acpNav/workspaceBundleBase"
        | "camber/acpNav/exportWorkspace"
        | "camber/acpNav/readWorkspaceBundle"
        | "camber/acpNav/writeWorkspaceBundle"
        | "camber/acpNav/importWorkspace"
        | "camber/acpNav/releaseWorkspaceBundle" => Ok(()),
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
    if host_id == "local" {
        return send_helper_request(app, &method, params).await;
    }
    let id = Uuid::parse_str(&host_id).map_err(|_| Error::transport("Invalid remote host ID"))?;
    let background = method == "camber/acpNav/list" && !request_keychain_access.unwrap_or(false);
    let sender = project_sender(app, id, background).await?;
    tokio::time::timeout(
        Duration::from_secs(210),
        bridge::call(sender, method, params, false),
    )
    .await
    .map_err(|_| Error::transport("Project request timed out; outcome unknown"))?
}

async fn project_sender(
    app: &AppHandle,
    id: Uuid,
    background: bool,
) -> Result<mpsc::Sender<bridge::Command>, Error> {
    let registry = app.state::<State>();
    let slot = enrolled_slot(app, id).await?;
    let mut cached = slot.lock().await;
    registry.projects.ensure_current(id, &slot)?;
    let profile = lookup_profile(app, id)?;
    if let Some(connection) = cached.as_ref() {
        if !connection.sender.is_closed() && profile.store_id.as_deref() == Some(&connection.store)
        {
            return Ok(connection.sender.clone());
        }
    }
    *cached = None;
    let (session, ws) = Session::open(app, profile, slot.clone(), background).await?;
    let _lock = registry.lifecycle.lock().await;
    session.check_current(app, &registry)?;
    let (sender, requests) = mpsc::channel(128);
    tauri::async_runtime::spawn(async move {
        let _lease = session.tunnel;
        bridge::run(ws, requests, Duration::from_secs(12), true).await;
    });
    *cached = Some(Connection {
        store: session.store,
        sender: sender.clone(),
    });
    Ok(sender)
}

pub(super) struct Session {
    id: Uuid,
    slot: Slot,
    client: ClientOrigin,
    tunnel: Option<Arc<Tunnel>>,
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
        let token = tauri::async_runtime::spawn_blocking(move || {
            if background {
                profiles::get_noninteractive(&credential_profile)
            } else {
                profiles::get(&credential_profile)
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
        })?;
        Ok((
            Self {
                id,
                slot,
                client,
                tunnel,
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
    ) -> Result<Socket, Error> {
        self.verify_current(app).await?;
        let socket = self
            .client
            .connect_git(&self.cookie, &self.store, stream_token)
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
            return Err(Error::transport(
                "Remote store changed. Open the host to reconnect.",
            ));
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

fn pin_store(previous: &mut Option<String>, store: &str) -> Result<(), String> {
    match previous {
        Some(id) if id != store => Err("Remote store changed. Open the host to reconnect.".into()),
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
            "workspaceRevision",
            "workspaceBundleBase",
            "exportWorkspace",
            "readWorkspaceBundle",
            "writeWorkspaceBundle",
            "importWorkspace",
            "releaseWorkspaceBundle",
        ] {
            let method = format!("camber/acpNav/{method}");
            assert!(authorize("main", &method).is_ok());
            for label in ["remote-abc-1", "licenses", "changelog", "main-2"] {
                assert!(authorize(label, &method).is_err());
            }
        }
        for method in [
            "camber/jsonrpc/request",
            "camber/acpNav/listAgentServers",
            "camber/acpNav/prepareGitSource",
            "camber/acpNav/prepareGitDestination",
            "list",
            "camber/acpNav/importWorkspace/",
        ] {
            assert!(authorize("main", method).is_err());
        }
    }
}
