// Paths come only from a native drop in this window or macOS's pasteboard.
// A webview cannot turn a server path into a read on the viewer.
use base64::{engine::general_purpose::STANDARD, Engine};
use serde::Serialize;
use std::{
    fs::OpenOptions,
    io::Read,
    path::PathBuf,
    sync::{Arc, Mutex},
    time::Instant,
};
use tauri::{DragDropEvent, Manager, Webview, WebviewWindow, WindowEvent};

use super::RemoteSessionId;
use tauri_plugin_dialog::DialogExt;

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ImportedFile {
    name: String,
    mime_type: &'static str,
    data: String,
}

pub(super) type DropSelection = Arc<Mutex<Option<(Instant, Vec<PathBuf>)>>>;

pub(super) fn watch(window: &WebviewWindow, selection: DropSelection) {
    // A top-level WebviewWindow receives drag and drop as a window event.
    window.on_window_event(move |event| match event {
        WindowEvent::DragDrop(DragDropEvent::Drop { paths, .. }) => {
            *selection.lock().unwrap() = Some((Instant::now(), paths.clone()));
        }
        WindowEvent::DragDrop(DragDropEvent::Enter { .. }) => {
            selection.lock().unwrap().take();
        }
        _ => {}
    });
}

pub(crate) async fn has_paste_focus(view: &Webview) -> Result<bool, String> {
    #[cfg(target_os = "macos")]
    {
        use objc2_app_kit::NSView;
        let (tx, rx) = tokio::sync::oneshot::channel();
        view.with_webview(move |native| {
            // WKWebView is an NSView, borrowed here on the AppKit main thread.
            let view = unsafe { &*native.inner().cast::<NSView>() };
            let focused = view.window().is_some_and(|win| {
                win.isKeyWindow()
                    && win
                        .firstResponder()
                        .and_then(|r| r.downcast::<NSView>().ok())
                        .is_some_and(|responder| responder.isDescendantOf(view))
            });
            let _ = tx.send(focused);
        })
        .map_err(|e| e.to_string())?;
        rx.await.map_err(|_| "The window closed".into())
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = view;
        Ok(false)
    }
}

#[tauri::command]
pub async fn read_clipboard_file_contents(
    window: Webview,
    remote_session: RemoteSessionId,
) -> Result<Vec<ImportedFile>, String> {
    super::require_session(&window, remote_session)?;
    if !has_paste_focus(&window).await? {
        return Err("Focus this window to paste files".into());
    }
    super::require_session(&window, remote_session)?;
    let app = window.app_handle().clone();
    tauri::async_runtime::spawn_blocking(move || {
        read(crate::file_tree_context_menu::clipboard_paths(&app)?)
    })
    .await
    .map_err(|_| "File import interrupted")?
}
#[tauri::command]
pub async fn take_dropped_file_contents(
    window: Webview,
    remote_session: RemoteSessionId,
) -> Result<Vec<ImportedFile>, String> {
    super::require_main(&window)?;
    let paths = window.state::<super::State>().take_drop(remote_session)?;
    tauri::async_runtime::spawn_blocking(move || read(paths))
        .await
        .map_err(|_| "File import interrupted")?
}
const FILE_LIMIT: u64 = 20 * 1024 * 1024;
const BATCH_LIMIT: u64 = 2 * FILE_LIMIT;
const MAX_FILES: usize = 128;

// Checking menu availability must not read file contents. The import itself
// rechecks limits against the opened file in case the clipboard or file changed.
pub(crate) fn can_import(paths: &[PathBuf]) -> bool {
    let mut remaining = BATCH_LIMIT;
    (1..=MAX_FILES).contains(&paths.len())
        && paths.iter().all(|path| {
            let Ok(metadata) = path.symlink_metadata() else {
                return false;
            };
            if !metadata.is_file() || metadata.len() > FILE_LIMIT.min(remaining) {
                return false;
            }
            remaining -= metadata.len();
            path.file_name().and_then(|name| name.to_str()).is_some()
        })
}

fn read(paths: Vec<PathBuf>) -> Result<Vec<ImportedFile>, String> {
    if paths.is_empty() || paths.len() > MAX_FILES {
        return Err("Select between 1 and 128 regular files".into());
    }
    let mut remaining = BATCH_LIMIT;
    let mut files = Vec::new();
    for path in paths {
        let name = path
            .file_name()
            .and_then(|n| n.to_str())
            .ok_or("Invalid filename")?;
        let mut options = OpenOptions::new();
        options.read(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.custom_flags(libc::O_NONBLOCK | libc::O_NOFOLLOW);
        }
        let file = options
            .open(&path)
            .map_err(|_| "Cannot read selected file")?;
        let metadata = file
            .metadata()
            .map_err(|_| "Cannot inspect selected file")?;
        let limit = FILE_LIMIT.min(remaining);
        if !metadata.is_file() {
            return Err("Select regular files".into());
        }
        if metadata.len() > limit {
            return Err("File selection exceeds the 20 MiB file or 40 MiB batch limit".into());
        }
        let mut bytes = Vec::new();
        file.take(limit + 1)
            .read_to_end(&mut bytes)
            .map_err(|_| "Cannot read selected file")?;
        if bytes.len() as u64 > limit {
            return Err("File grew beyond the import limit".into());
        }
        remaining -= bytes.len() as u64;
        let mime_type =
            crate::settings::image_mime_type(name).unwrap_or("application/octet-stream");
        files.push(ImportedFile {
            name: name.into(),
            mime_type,
            data: STANDARD.encode(bytes),
        });
    }
    Ok(files)
}
#[derive(Serialize)]
pub struct ProjectIconFile {
    path: String,
    data: String,
}

#[tauri::command]
pub async fn select_project_icon_file(
    window: Webview,
    project_path: Option<PathBuf>,
    remote_session: Option<RemoteSessionId>,
) -> Result<Option<ProjectIconFile>, String> {
    if let Some(session) = remote_session {
        super::require_session(&window, session)?;
    }
    let remote = remote_session.is_some();
    if crate::bundle_guard::bundle_replaced() {
        return Err("Restart Camber to open the file picker".into());
    }

    let mut dialog = window
        .dialog()
        .file()
        .set_parent(&window.window())
        .set_title("Choose Project Icon")
        .add_filter(
            "Images",
            &["png", "svg", "ico", "jpg", "jpeg", "gif", "webp"],
        );
    if let Some(path) = project_path.filter(|path| !remote && path.is_dir()) {
        dialog = dialog.set_directory(path);
    }

    let (tx, rx) = tokio::sync::oneshot::channel();
    dialog.pick_file(move |selection| {
        let _ = tx.send(selection);
    });
    let Some(file) = rx.await.map_err(|_| "File picker closed unexpectedly")? else {
        return Ok(None);
    };
    let path = file.into_path().map_err(|_| "Invalid image file")?;
    tauri::async_runtime::spawn_blocking(move || read_project_icon(path, remote))
        .await
        .map_err(|_| "File import interrupted")?
        .map(Some)
}

fn read_project_icon(path: PathBuf, remote: bool) -> Result<ProjectIconFile, String> {
    let mut options = OpenOptions::new();
    options.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.custom_flags(libc::O_NONBLOCK);
    }
    let file = options.open(&path).map_err(|err| err.to_string())?;
    if !file.metadata().map_err(|err| err.to_string())?.is_file() {
        return Err("Choose a regular image file".into());
    }
    const MAX_ICON_BYTES: u64 = 2 * 1024 * 1024;
    let mut bytes = Vec::new();
    file.take(MAX_ICON_BYTES + 1)
        .read_to_end(&mut bytes)
        .map_err(|err| err.to_string())?;
    if bytes.len() as u64 > MAX_ICON_BYTES {
        return Err("Choose an icon smaller than 2 MB".into());
    }
    let name = if remote {
        path.file_name()
            .ok_or("Invalid image filename")?
            .to_string_lossy()
    } else {
        path.to_string_lossy()
    };
    Ok(ProjectIconFile {
        path: name.into_owned(),
        data: STANDARD.encode(bytes),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn project_icon_import_keeps_the_local_path_out_of_remote_windows() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("logo.png");
        std::fs::write(&path, b"fixture").unwrap();
        let local = read_project_icon(path.clone(), false).unwrap();
        assert_eq!(local.path, path.to_string_lossy());
        let remote = read_project_icon(path, true).unwrap();
        assert_eq!(remote.path, "logo.png");
        assert_eq!(remote.data, local.data);
    }
    #[test]
    fn imports_only_selected_regular_files() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("image.png");
        std::fs::write(&path, b"fixture").unwrap();
        assert!(can_import(std::slice::from_ref(&path)));
        assert!(!can_import(&[dir.path().into()]));
        let file = read(vec![path.clone()]).unwrap().remove(0);
        assert_eq!(file.name, "image.png");
        assert_eq!(file.mime_type, "image/png");
        assert_eq!(file.data, STANDARD.encode(b"fixture"));
        assert!(read(vec![dir.path().into()]).is_err());
        #[cfg(unix)]
        {
            let link = dir.path().join("link");
            std::os::unix::fs::symlink(&path, &link).unwrap();
            assert!(!can_import(std::slice::from_ref(&link)));
            assert!(read(vec![link]).is_err());
        }
        std::fs::File::create(&path)
            .unwrap()
            .set_len(FILE_LIMIT + 1)
            .unwrap();
        assert!(!can_import(std::slice::from_ref(&path)));
        assert!(read(vec![path]).is_err());
    }
}
