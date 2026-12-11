//! Local storage for remote-host device tokens in macOS debug builds.
use super::{credential, AppHandle, Manager, Profile, SETTINGS_LOCK};
use serde::{Deserialize, Serialize};
use std::{
    fs::{self, DirBuilder, OpenOptions},
    io::ErrorKind,
    os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt},
    path::{Path, PathBuf},
};
use tempfile::NamedTempFile;

const STORE_ERROR: &str = "Could not access the development host credential store";

#[derive(Serialize, Deserialize)]
struct DeviceCredential {
    url: String,
    token: String,
}

fn directory(app: &AppHandle) -> Result<PathBuf, String> {
    let config = app.path().app_config_dir().map_err(|_| STORE_ERROR)?;
    fs::create_dir_all(&config).map_err(|_| STORE_ERROR)?;
    let dir = config.join("dev-host-credentials");
    match DirBuilder::new().mode(0o700).create(&dir) {
        Ok(()) => {}
        Err(e) if e.kind() == ErrorKind::AlreadyExists => {}
        Err(_) => return Err(STORE_ERROR.into()),
    }
    let meta = dir.symlink_metadata().map_err(|_| STORE_ERROR)?;
    if !meta.is_dir() || meta.permissions().mode() & 0o077 != 0 {
        return Err("Development host credentials require a private directory (0700)".into());
    }
    Ok(dir)
}

fn read(dir: &Path, profile: &Profile) -> Result<Option<String>, String> {
    let file = match OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(dir.join(profile.id.to_string()))
    {
        Ok(file) => file,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(None),
        Err(_) => return Err(STORE_ERROR.into()),
    };
    let meta = file.metadata().map_err(|_| STORE_ERROR)?;
    if !meta.is_file() || meta.permissions().mode() & 0o077 != 0 {
        return Err("Development host credentials require a private file (0600)".into());
    }
    let saved: DeviceCredential = serde_json::from_reader(file).map_err(|_| STORE_ERROR)?;
    if saved.url != profile.url || saved.token.is_empty() {
        return Err(
            "Invalid development host credential. Pair this Mac with the host again.".into(),
        );
    }
    Ok(Some(saved.token))
}

fn write(dir: &Path, profile: &Profile, token: &str) -> Result<(), String> {
    let file = NamedTempFile::new_in(dir).map_err(|_| STORE_ERROR)?;
    serde_json::to_writer(
        file.as_file(),
        &DeviceCredential {
            url: profile.url.clone(),
            token: token.into(),
        },
    )
    .map_err(|_| STORE_ERROR)?;
    file.as_file().sync_all().map_err(|_| STORE_ERROR)?;
    file.persist(dir.join(profile.id.to_string()))
        .map_err(|_| STORE_ERROR)?;
    Ok(())
}

pub fn save(app: &AppHandle, profile: &Profile, token: &str) -> Result<(), String> {
    let _guard = SETTINGS_LOCK.lock().map_err(|_| STORE_ERROR)?;
    write(&directory(app)?, profile, token)
}

pub fn get(app: &AppHandle, profile: &Profile) -> Result<String, String> {
    load(app, profile, credential::get)
}

pub fn get_noninteractive(app: &AppHandle, profile: &Profile) -> Result<String, String> {
    load(app, profile, credential::get_noninteractive)
}

fn load(
    app: &AppHandle,
    profile: &Profile,
    legacy: fn(&AppHandle, &Profile) -> Result<String, String>,
) -> Result<String, String> {
    let dir = directory(app)?;
    if let Some(token) = read(&dir, profile)? {
        return Ok(token);
    }
    // Existing pairings predate the file store. Keep their Keychain item for
    // any installed app that shares the pairing. Never hold the settings lock
    // across the macOS authorization dialog.
    let token = legacy(app, profile)?;
    let _guard = SETTINGS_LOCK.lock().map_err(|_| STORE_ERROR)?;
    if !super::list(app)?
        .iter()
        .any(|p| p.id == profile.id && p.url == profile.url)
    {
        return Err("Remote server removed".into());
    }
    if let Some(current) = read(&dir, profile)? {
        return Ok(current);
    }
    write(&dir, profile, &token)?;
    Ok(token)
}

pub fn remove(app: &AppHandle, profile: &Profile) -> Result<(), String> {
    match fs::remove_file(directory(app)?.join(profile.id.to_string())) {
        Ok(()) => Ok(()),
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(()),
        Err(_) => Err(STORE_ERROR.into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use uuid::Uuid;

    fn profile() -> Profile {
        serde_json::from_value(serde_json::json!({
            "id": Uuid::new_v4(), "name": "Builder", "url": "https://builder.test",
        }))
        .unwrap()
    }

    #[test]
    fn credentials_survive_reopen_and_rotation_and_remain_bound_to_the_enrolled_origin() {
        let dir = tempfile::tempdir().unwrap();
        let mut p = profile();
        assert!(read(dir.path(), &p).unwrap().is_none());
        write(dir.path(), &p, "initial").unwrap();
        write(dir.path(), &p, "rotated").unwrap();
        assert_eq!(read(dir.path(), &p).unwrap().as_deref(), Some("rotated"));
        let file = dir.path().join(p.id.to_string());
        assert_eq!(file.metadata().unwrap().permissions().mode() & 0o777, 0o600);
        p.url = "https://other.test".into();
        assert!(read(dir.path(), &p).is_err());
        assert!(read(dir.path(), &profile()).unwrap().is_none());
    }

    #[test]
    fn rejects_public_files_and_symlinks() {
        let dir = tempfile::tempdir().unwrap();
        let p = profile();
        write(dir.path(), &p, "test").unwrap();
        let path = dir.path().join(p.id.to_string());
        fs::set_permissions(&path, fs::Permissions::from_mode(0o644)).unwrap();
        assert!(read(dir.path(), &p).is_err());
        let other = profile();
        std::os::unix::fs::symlink(&path, dir.path().join(other.id.to_string())).unwrap();
        assert!(read(dir.path(), &other).is_err());
    }
}
