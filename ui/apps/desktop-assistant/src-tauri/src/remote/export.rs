//! Keep the path returned by the Mac save panel inside this command. Only a
//! basename hint can come from the helper and the viewer chooses the actual destination.
use serde::Deserialize;
use tauri::Webview;
use tauri_plugin_dialog::DialogExt;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Options {
    contents: String,
    default_file_name: Option<String>,
    title: Option<String>,
    filters: Option<Vec<Filter>>,
}
#[derive(Deserialize)]
struct Filter {
    name: String,
    extensions: Vec<String>,
}

#[tauri::command]
pub async fn save_remote_text_export(
    window: Webview,
    options: Options,
    remote_session: super::RemoteSessionId,
) -> Result<Option<String>, String> {
    super::require_session(&window, remote_session)?;
    if crate::bundle_guard::bundle_replaced() {
        return Err("Restart Amber to open the save panel".into());
    }
    let mut dialog = window.dialog().file().set_parent(&window.window());
    if let Some(title) = options.title {
        dialog = dialog.set_title(title)
    }
    if let Some(name) = options
        .default_file_name
        .as_deref()
        .and_then(|s| std::path::Path::new(s).file_name())
        .and_then(|s| s.to_str())
    {
        dialog = dialog.set_file_name(name);
    }
    for filter in options.filters.unwrap_or_default() {
        let extensions: Vec<_> = filter.extensions.iter().map(String::as_str).collect();
        dialog = dialog.add_filter(filter.name, &extensions);
    }
    let (tx, rx) = tokio::sync::oneshot::channel();
    dialog.save_file(move |selection| {
        let _ = tx.send(selection);
    });
    let Some(file) = rx.await.map_err(|_| "Save panel closed unexpectedly")? else {
        return Ok(None);
    };
    let path = file.into_path().map_err(|_| "Invalid save destination")?;
    std::fs::write(&path, options.contents).map_err(|e| e.to_string())?;
    Ok(Some(path.to_string_lossy().into_owned()))
}
