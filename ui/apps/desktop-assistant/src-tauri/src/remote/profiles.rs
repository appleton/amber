use serde::{Deserialize, Serialize};
use std::{fs, io::ErrorKind, sync::Mutex};
use tauri::{AppHandle, Manager};
use uuid::Uuid;

#[derive(Clone, Copy, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Transport {
    #[default]
    Tailscale,
    Ssh,
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Profile {
    pub id: Uuid,
    pub name: String,
    pub url: String,
    #[serde(default)]
    pub transport: Transport,
    pub ca_pem: Option<String>,
    pub store_id: Option<String>,
    pub last_connected: Option<String>,
    /// Appearance chosen in the Hosts panel. Absent on profiles saved before
    /// hosts could be customised; the UI falls back to its defaults.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub color: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ssh_target: Option<String>,
}

/// Icon ids the Hosts panel offers; anything else is rejected so the settings
/// file only ever holds values the UI can render.
pub const ICONS: &[&str] = &[
    "globe",
    "server",
    "cloud",
    "laptop",
    "mac-mini",
    "mac-studio",
    "desktop",
];

pub fn validate_name(name: &str) -> Result<&str, String> {
    let name = name.trim();
    if name.is_empty() || name.len() > 128 || name.chars().any(char::is_control) {
        return Err("Enter a server name of up to 128 bytes".into());
    }
    Ok(name)
}

pub fn validate_icon(icon: Option<String>) -> Result<Option<String>, String> {
    match icon {
        Some(icon) if !ICONS.contains(&icon.as_str()) => Err("Unknown host icon".into()),
        icon => Ok(icon),
    }
}

/// Colours are stored as `#rrggbb`.
pub fn validate_color(color: Option<String>) -> Result<Option<String>, String> {
    match color {
        Some(color)
            if color.len() != 7
                || !color.starts_with('#')
                || !color[1..].chars().all(|c| c.is_ascii_hexdigit()) =>
        {
            Err("Host colour must be a #rrggbb value".into())
        }
        color => Ok(color.map(|c| c.to_ascii_lowercase())),
    }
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
    use super::{AppHandle, Profile};
    use security_framework::item::{ItemClass, ItemSearchOptions, SearchResult};
    use security_framework::os::macos::keychain::SecKeychain;
    use security_framework::passwords::*;
    use std::sync::Mutex;

    const SERVICE: &str = "io.github.appleton.amber.remote-device";
    const LEGACY_SERVICE: &str = "io.github.appleton.camber.remote-device";
    const UNAVAILABLE: &str = "Device credential unavailable in Keychain";
    // Legacy login keychain interaction is process-wide. Serialize Amber's
    // Keychain operations while a catalog query temporarily disables it.
    static KEYCHAIN_ACCESS: Mutex<()> = Mutex::new(());

    fn account(p: &Profile) -> String {
        format!("{}@{}", p.id, p.url)
    }
    #[cfg(not(debug_assertions))]
    pub fn save(_: &AppHandle, p: &Profile, token: &str) -> Result<(), String> {
        let _access = KEYCHAIN_ACCESS.lock().map_err(|_| UNAVAILABLE)?;
        set_generic_password(SERVICE, &account(p), token.as_bytes())
            .map_err(|_| "Cannot save device credential in Keychain".into())
    }
    pub fn get(_: &AppHandle, p: &Profile) -> Result<String, String> {
        let _access = KEYCHAIN_ACCESS.lock().map_err(|_| UNAVAILABLE)?;
        let bytes = get_generic_password(SERVICE, &account(p))
            .or_else(|error| {
                if error.code() == -25300 {
                    get_generic_password(LEGACY_SERVICE, &account(p))
                } else {
                    Err(error)
                }
            })
            .map_err(|e| match e.code() {
                -25300 => "Saved credential missing. Pair this Mac with the host again.",
                -128 => "Keychain access was cancelled.",
                _ => UNAVAILABLE,
            })?;
        String::from_utf8(bytes).map_err(|_| "Invalid device credential".into())
    }
    pub fn get_noninteractive(_: &AppHandle, p: &Profile) -> Result<String, String> {
        // Catalogs refresh concurrently. Wait for another host's lookup before
        // inspecting this credential; lock contention says nothing about access.
        let _access = KEYCHAIN_ACCESS.lock().map_err(|_| UNAVAILABLE)?;
        let _legacy_no_ui = if SecKeychain::user_interaction_allowed().map_err(|_| UNAVAILABLE)? {
            Some(SecKeychain::disable_user_interaction().map_err(|_| UNAVAILABLE)?)
        } else {
            None
        };
        let search = |service| {
            ItemSearchOptions::new()
                .class(ItemClass::generic_password())
                .service(service)
                .account(&account(p))
                .limit(1)
                .load_data(true)
                .skip_authenticated_items(true)
                .search()
        };
        let results = match search(SERVICE) {
            Ok(items) if !items.is_empty() => items,
            Ok(_) => search(LEGACY_SERVICE).map_err(|_| UNAVAILABLE)?,
            Err(error) if error.code() == -25300 => {
                search(LEGACY_SERVICE).map_err(|_| UNAVAILABLE)?
            }
            Err(_) => return Err(UNAVAILABLE.into()),
        };
        credential_from_search(results)
    }

    fn credential_from_search(mut results: Vec<SearchResult>) -> Result<String, String> {
        if results.len() == 1 {
            if let Some(SearchResult::Data(bytes)) = results.pop() {
                return String::from_utf8(bytes).map_err(|_| "Invalid device credential".into());
            }
        }
        Err(UNAVAILABLE.into())
    }

    #[cfg(not(debug_assertions))]
    pub fn remove(_: &AppHandle, p: &Profile) -> Result<(), String> {
        let _access = KEYCHAIN_ACCESS.lock().map_err(|_| UNAVAILABLE)?;
        for service in [SERVICE, LEGACY_SERVICE] {
            match delete_generic_password(service, &account(p)) {
                Ok(()) => {}
                Err(error) if error.code() == -25300 => {}
                Err(_) => return Err("Cannot remove device credential from Keychain".into()),
            }
        }
        Ok(())
    }

    #[cfg(test)]
    #[test]
    fn catalog_credential_requires_one_valid_data_result() {
        use SearchResult::Data;

        assert_eq!(
            credential_from_search(vec![Data(b"test".to_vec())]).unwrap(),
            "test"
        );
        assert_eq!(credential_from_search(vec![]).unwrap_err(), UNAVAILABLE);
        assert_eq!(
            credential_from_search(vec![Data(vec![1]), Data(vec![2])]).unwrap_err(),
            UNAVAILABLE,
        );
        assert_eq!(
            credential_from_search(vec![Data(vec![0xff])]).unwrap_err(),
            "Invalid device credential",
        );
    }
}
#[cfg(not(target_os = "macos"))]
mod credential {
    use super::{AppHandle, Profile};
    pub fn save(_: &AppHandle, _: &Profile, _: &str) -> Result<(), String> {
        Err("Requires macOS Keychain".into())
    }
    pub fn get(_: &AppHandle, _: &Profile) -> Result<String, String> {
        Err("Requires macOS Keychain".into())
    }
    pub fn get_noninteractive(app: &AppHandle, p: &Profile) -> Result<String, String> {
        get(app, p)
    }
    pub fn remove(_: &AppHandle, _: &Profile) -> Result<(), String> {
        Err("Requires macOS Keychain".into())
    }
}
#[cfg(all(debug_assertions, target_os = "macos"))]
#[path = "dev_credentials.rs"]
mod dev_credentials;
#[cfg(not(all(debug_assertions, target_os = "macos")))]
pub use credential::{get, get_noninteractive, remove, save};
#[cfg(all(debug_assertions, target_os = "macos"))]
pub use dev_credentials::{get, get_noninteractive, remove, save};

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn profiles_saved_before_appearance_fields_still_load() {
        let profiles: Vec<Profile> = serde_json::from_str(
            r#"[{"id":"6f1c1f5e-8d1b-4c1a-9a43-2f1f1e0f3a10","name":"Build","url":"https://build.test","caPem":null,"storeId":null,"lastConnected":null}]"#,
        )
        .unwrap();
        assert_eq!(profiles[0].icon, None);
        assert_eq!(profiles[0].color, None);
        assert_eq!(profiles[0].ssh_target, None);
        assert_eq!(profiles[0].transport, Transport::Tailscale);
    }

    #[test]
    fn validates_appearance() {
        assert_eq!(validate_name("  Build Mac  ").unwrap(), "Build Mac");
        assert!(validate_name("   ").is_err());
        assert!(validate_name("a\nb").is_err());
        assert_eq!(
            validate_icon(Some("mac-studio".into())).unwrap().as_deref(),
            Some("mac-studio")
        );
        assert!(validate_icon(Some("rocket".into())).is_err());
        assert_eq!(validate_icon(None).unwrap(), None);
        assert_eq!(
            validate_color(Some("#0A84FF".into())).unwrap().as_deref(),
            Some("#0a84ff")
        );
        assert!(validate_color(Some("blue".into())).is_err());
        assert!(validate_color(Some("#0a84fg".into())).is_err());
    }
}
