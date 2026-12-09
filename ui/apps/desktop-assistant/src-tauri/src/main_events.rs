//! Private to the main webview. A global Tauri event listener can match
//! targeted events, so local helper and terminal data use a bound IPC channel.
use serde::Serialize;
use serde_json::{json, Value};
use std::sync::Mutex;
use tauri::{ipc::Channel, AppHandle, Manager, State, Webview};

#[derive(Default)]
pub struct MainEvents(Mutex<Option<Channel<Value>>>);

#[tauri::command]
pub async fn bind_main_events(
    window: Webview,
    state: State<'_, MainEvents>,
    channel: Channel<Value>,
) -> Result<(), String> {
    if window.label() != "main" {
        return Err("Local window required".into());
    }
    window
        .state::<crate::remote::State>()
        .close_panes(&window)
        .await?;
    *state.0.lock().unwrap() = Some(channel);
    Ok(())
}

pub fn send(app: &AppHandle, event: &str, payload: impl Serialize) -> Result<(), String> {
    app.state::<MainEvents>()
        .0
        .lock()
        .unwrap()
        .as_ref()
        .ok_or("Main window not ready")?
        .send(json!({ "event": event, "payload": payload }))
        .map_err(|e| e.to_string())
}
