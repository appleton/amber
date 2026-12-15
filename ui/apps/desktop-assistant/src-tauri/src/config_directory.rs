//! Keep this protocol in sync with pkg/common/userconfig/migrate*.go.
//! Every default config reader/writer must finish migration before using Amber.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};

pub fn prepare(home: &Path) -> io::Result<PathBuf> {
    #[cfg(unix)]
    {
        use std::os::unix::fs::DirBuilderExt;
        fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(home)?;
    }
    #[cfg(not(unix))]
    fs::create_dir_all(home)?;
    let _lock = lock_home(home)?;
    let legacy = home.join("poolside");
    let current = home.join("amber");
    let needs_move = matches!(fs::symlink_metadata(&current), Err(err) if err.kind() == io::ErrorKind::NotFound)
        || fs::read_link(&current).is_ok_and(|target| target == Path::new("amber"));
    // Config/state/cache homes can coincide under explicit XDG settings.
    let _leases = if needs_move {
        lock_storage_leases(&legacy)?
    } else {
        Vec::new()
    };
    match fs::symlink_metadata(&current) {
        Err(err) if err.kind() == io::ErrorKind::NotFound => match fs::symlink_metadata(&legacy) {
            Ok(_) => {
                require_directory(&legacy)?;
                // Reserve without replacing anything. If interrupted, the
                // self-link marks a migration that can safely be retried.
                #[cfg(unix)]
                std::os::unix::fs::symlink("amber", &current)?;
            }
            Err(err) if err.kind() == io::ErrorKind::NotFound => {
                #[cfg(unix)]
                {
                    use std::os::unix::fs::DirBuilderExt;
                    fs::DirBuilder::new().mode(0o700).create(&current)?;
                }
                #[cfg(not(unix))]
                fs::create_dir(&current)?;
            }
            Err(err) => return Err(err),
        },
        Err(err) => return Err(err),
        Ok(_) => {}
    }
    if fs::read_link(&current).is_ok_and(|target| target == Path::new("amber")) {
        require_directory(&legacy)?;
        // Atomic exchange leaves legacy readers/writers a working path at
        // every instant, including older helpers that do not take our lock.
        swap_directory(&legacy, &current)?;
    }
    require_directory(&current)?;
    // Never merge existing directories or replace a legacy path.
    // Fresh installs also get the compatibility link.
    #[cfg(unix)]
    match std::os::unix::fs::symlink("amber", &legacy) {
        Ok(()) => {}
        Err(err) if err.kind() == io::ErrorKind::AlreadyExists => {}
        Err(err) => return Err(err),
    }
    Ok(current)
}

fn require_directory(path: &Path) -> io::Result<()> {
    if !fs::metadata(path)?.is_dir() {
        return Err(io::Error::other(format!(
            "Config path is not a directory: {}",
            path.display()
        )));
    }
    Ok(())
}

#[cfg(unix)]
fn lock_home(home: &Path) -> io::Result<fs::File> {
    use std::os::fd::AsRawFd;
    use std::time::{Duration, Instant};

    let file = fs::File::open(home)?;
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        if unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } == 0 {
            return Ok(file); // Closing the descriptor releases the lock.
        }
        let err = io::Error::last_os_error();
        if err.kind() != io::ErrorKind::WouldBlock || Instant::now() >= deadline {
            return Err(err);
        }
        std::thread::sleep(Duration::from_millis(10));
    }
}

#[cfg(unix)]
fn lock_storage_leases(legacy: &Path) -> io::Result<Vec<fs::File>> {
    use std::os::fd::AsRawFd;
    use std::os::unix::fs::OpenOptionsExt;
    let entries = match fs::read_dir(legacy) {
        Ok(entries) => entries,
        Err(err) if err.kind() == io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(err) => return Err(err),
    };
    let mut paths = Vec::new();
    for entry in entries {
        let entry = entry?;
        let name = entry.file_name();
        let name = name.to_string_lossy();
        if name.ends_with(".owned.lock") {
            paths.push(entry.path());
        }
        if name.ends_with(".db.owned-v2") && entry.path().is_dir() {
            for child in fs::read_dir(entry.path())? {
                let child = child?;
                if child.file_name().to_string_lossy().ends_with(".owned.lock") {
                    paths.push(child.path());
                }
            }
        }
    }
    let mut locks = Vec::new();
    for path in paths {
        let file = fs::OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW)
            .open(path)?;
        if unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } != 0 {
            return Err(io::Error::other(
                "Close other Amber instances before migrating storage",
            ));
        }
        locks.push(file);
    }
    Ok(locks)
}

#[cfg(not(unix))]
fn lock_storage_leases(_: &Path) -> io::Result<Vec<fs::File>> {
    Ok(Vec::new())
}

#[cfg(any(target_os = "macos", target_os = "linux"))]
fn swap_directory(from: &Path, to: &Path) -> io::Result<()> {
    use std::ffi::CString;
    use std::os::unix::ffi::OsStrExt;

    let from = CString::new(from.as_os_str().as_bytes())?;
    let to = CString::new(to.as_os_str().as_bytes())?;
    #[cfg(target_os = "macos")]
    let result = unsafe { libc::renamex_np(from.as_ptr(), to.as_ptr(), libc::RENAME_SWAP) };
    #[cfg(target_os = "linux")]
    let result = unsafe {
        libc::renameat2(
            libc::AT_FDCWD,
            from.as_ptr(),
            libc::AT_FDCWD,
            to.as_ptr(),
            libc::RENAME_EXCHANGE,
        )
    };
    if result == 0 {
        Ok(())
    } else {
        Err(io::Error::last_os_error())
    }
}

#[cfg(not(unix))]
fn lock_home(_: &Path) -> io::Result<fs::File> {
    Err(io::Error::other("Config migration requires macOS or Linux"))
}

#[cfg(not(any(target_os = "macos", target_os = "linux")))]
fn swap_directory(_: &Path, _: &Path) -> io::Result<()> {
    Err(io::Error::other("Config migration requires macOS or Linux"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{symlink, MetadataExt, PermissionsExt};

    #[test]
    fn migration_preserves_opaque_config_and_legacy_writes() {
        let root = tempfile::tempdir().unwrap();
        let home = root.path();
        let legacy = home.join("poolside");
        fs::create_dir_all(legacy.join("skills/custom")).unwrap();
        let contents = b"{ malformed config must survive";
        fs::write(legacy.join("assistant.json"), contents).unwrap();
        fs::set_permissions(
            legacy.join("assistant.json"),
            fs::Permissions::from_mode(0o600),
        )
        .unwrap();
        fs::write(legacy.join("skills/custom/SKILL.md"), b"custom").unwrap();
        symlink("assistant.json", legacy.join("relative-link")).unwrap();
        let inode = fs::metadata(&legacy).unwrap().ino();
        let current = prepare(home).unwrap();
        assert_eq!(current, home.join("amber"));
        assert_eq!(fs::metadata(&current).unwrap().ino(), inode);
        assert_eq!(fs::read(current.join("assistant.json")).unwrap(), contents);
        assert_eq!(
            fs::metadata(current.join("assistant.json"))
                .unwrap()
                .permissions()
                .mode()
                & 0o777,
            0o600
        );
        assert_eq!(
            fs::read(current.join("skills/custom/SKILL.md")).unwrap(),
            b"custom"
        );
        assert_eq!(
            fs::read_link(current.join("relative-link")).unwrap(),
            PathBuf::from("assistant.json")
        );
        fs::write(legacy.join("replacement"), b"changed").unwrap();
        fs::rename(legacy.join("replacement"), legacy.join("assistant.json")).unwrap();
        prepare(home).unwrap();
        assert_eq!(
            fs::read(current.join("assistant.json")).unwrap(),
            b"changed"
        );
    }

    #[test]
    fn fresh_and_interrupted_migrations_are_repeatable() {
        for interrupted in [false, true] {
            let root = tempfile::tempdir().unwrap();
            let home = root.path().join("config");
            if interrupted {
                fs::create_dir_all(home.join("amber")).unwrap();
                fs::write(home.join("amber/assistant.json"), b"saved").unwrap();
            }
            prepare(&home).unwrap();
            prepare(&home).unwrap();
            assert_eq!(
                fs::read_link(home.join("poolside")).unwrap(),
                PathBuf::from("amber")
            );
            assert_eq!(home.join("amber/assistant.json").exists(), interrupted);
        }
    }

    #[test]
    fn existing_directories_are_never_merged_or_overwritten() {
        let root = tempfile::tempdir().unwrap();
        let home = root.path();
        for name in ["poolside", "amber"] {
            fs::create_dir(home.join(name)).unwrap();
            fs::write(home.join(name).join("assistant.json"), name).unwrap();
        }
        fs::write(home.join("poolside/legacy-only"), b"keep").unwrap();
        prepare(home).unwrap();
        for name in ["poolside", "amber"] {
            assert_eq!(
                fs::read_to_string(home.join(name).join("assistant.json")).unwrap(),
                name
            );
        }
        assert!(!home.join("amber/legacy-only").exists());
    }

    #[test]
    fn symlinked_legacy_config_keeps_its_target() {
        let root = tempfile::tempdir().unwrap();
        let home = root.path();
        fs::create_dir(home.join("custom")).unwrap();
        fs::write(home.join("custom/assistant.json"), b"custom").unwrap();
        symlink("custom", home.join("poolside")).unwrap();
        prepare(home).unwrap();
        assert_eq!(
            fs::read_link(home.join("amber")).unwrap(),
            PathBuf::from("custom")
        );
        assert_eq!(
            fs::read(home.join("poolside/assistant.json")).unwrap(),
            b"custom"
        );
    }

    #[test]
    fn invalid_paths_fail_without_mutation() {
        for name in ["poolside", "amber"] {
            for link in [false, true] {
                let root = tempfile::tempdir().unwrap();
                let path = root.path().join(name);
                if link {
                    symlink("missing", &path).unwrap();
                } else {
                    fs::write(&path, b"keep").unwrap();
                }
                assert!(prepare(root.path()).is_err());
                assert_eq!(fs::read_dir(root.path()).unwrap().count(), 1);
            }
        }
    }

    #[test]
    fn migration_preserves_empty_destination() {
        let root = tempfile::tempdir().unwrap();
        let from = root.path().join("poolside");
        let to = root.path().join("amber");
        fs::create_dir(&from).unwrap();
        fs::create_dir(&to).unwrap();
        prepare(root.path()).unwrap();
        assert!(from.is_dir());
        assert!(to.is_dir());
    }

    #[test]
    fn interrupted_reservation_is_resumed() {
        let root = tempfile::tempdir().unwrap();
        let home = root.path();
        fs::create_dir(home.join("poolside")).unwrap();
        fs::write(home.join("poolside/assistant.json"), b"saved").unwrap();
        symlink("amber", home.join("amber")).unwrap();
        prepare(home).unwrap();
        assert_eq!(
            fs::read(home.join("amber/assistant.json")).unwrap(),
            b"saved"
        );
        assert_eq!(
            fs::read_link(home.join("poolside")).unwrap(),
            PathBuf::from("amber")
        );
    }

    #[test]
    fn live_writer_prevents_storage_exchange() {
        let root = tempfile::tempdir().unwrap();
        let legacy = root.path().join("poolside");
        let owned = legacy.join("acp-nav-v1.db.owned-v2");
        fs::create_dir_all(&owned).unwrap();
        fs::write(owned.join("nav.db.owned.lock"), b"").unwrap();
        let leases = lock_storage_leases(&legacy).unwrap();
        assert!(prepare(root.path()).is_err());
        assert!(!root.path().join("amber").exists());
        assert!(owned.exists());
        drop(leases);
        prepare(root.path()).unwrap();
        assert!(root.path().join("amber/acp-nav-v1.db.owned-v2").exists());
    }

    #[test]
    fn concurrent_migrators_share_one_directory() {
        let root = tempfile::tempdir().unwrap();
        let home = root.path();
        fs::create_dir(home.join("poolside")).unwrap();
        fs::write(home.join("poolside/settings.yaml"), b"saved").unwrap();
        std::thread::scope(|scope| {
            let handles: Vec<_> = (0..8).map(|_| scope.spawn(|| prepare(home))).collect();
            for handle in handles {
                assert_eq!(handle.join().unwrap().unwrap(), home.join("amber"));
            }
        });
        assert_eq!(
            fs::read(home.join("amber/settings.yaml")).unwrap(),
            b"saved"
        );
    }
}
