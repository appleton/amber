use serde::{Deserialize, Serialize};
use std::{fs, io::ErrorKind, sync::Mutex};
use tauri::{AppHandle, Manager};
use uuid::Uuid;

#[derive(Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Profile {
    pub id: Uuid,
    pub name: String,
    pub url: String,
    pub ca_pem: Option<String>,
    pub store_id: Option<String>,
    pub last_connected: Option<String>,
}

static SETTINGS_LOCK: Mutex<()> = Mutex::new(());
pub fn list(app: &AppHandle) -> Result<Vec<Profile>, String> {
    let path = app
        .path()
        .app_config_dir()
        .map_err(|e| e.to_string())?
        .join("remote-servers.json");
    match fs::read(path) {
        Ok(bytes) => {
            serde_json::from_slice(&bytes).map_err(|_| "Invalid remote server settings".into())
        }
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(Vec::new()),
        Err(e) => Err(e.to_string()),
    }
}
pub fn update(
    app: &AppHandle,
    f: impl FnOnce(&mut Vec<Profile>) -> Result<(), String>,
) -> Result<(), String> {
    let _guard = SETTINGS_LOCK.lock().unwrap();
    let mut profiles = list(app)?;
    f(&mut profiles)?;
    let dir = app.path().app_config_dir().map_err(|e| e.to_string())?;
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    let tmp = dir.join("remote-servers.json.tmp");
    fs::write(
        &tmp,
        serde_json::to_vec(&profiles).map_err(|e| e.to_string())?,
    )
    .map_err(|e| e.to_string())?;
    fs::rename(tmp, dir.join("remote-servers.json")).map_err(|e| e.to_string())
}

#[cfg(target_os = "macos")]
mod credential {
    use super::Profile;
    use security_framework::passwords::*;
    const SERVICE: &str = "io.github.appleton.camber.remote-device";
    fn account(p: &Profile) -> String {
        format!("{}@{}", p.id, p.url)
    }
    pub fn save(p: &Profile, token: &str) -> Result<(), String> {
        set_generic_password(SERVICE, &account(p), token.as_bytes())
            .map_err(|_| "Cannot save device credential in Keychain".into())
    }
    pub fn get(p: &Profile) -> Result<String, String> {
        let bytes = get_generic_password(SERVICE, &account(p))
            .map_err(|_| "Device credential unavailable in Keychain")?;
        String::from_utf8(bytes).map_err(|_| "Invalid device credential".into())
    }
    pub fn remove(p: &Profile) -> Result<(), String> {
        match delete_generic_password(SERVICE, &account(p)) {
            Ok(()) => Ok(()),
            Err(e) if e.code() == -25300 => Ok(()),
            Err(_) => Err("Cannot remove device credential from Keychain".into()),
        }
    }
}
#[cfg(not(target_os = "macos"))]
mod credential {
    use super::Profile;
    pub fn save(_: &Profile, _: &str) -> Result<(), String> {
        Err("Requires macOS Keychain".into())
    }
    pub fn get(_: &Profile) -> Result<String, String> {
        Err("Requires macOS Keychain".into())
    }
    pub fn remove(_: &Profile) -> Result<(), String> {
        Err("Requires macOS Keychain".into())
    }
}
pub use credential::{get, remove, save};
