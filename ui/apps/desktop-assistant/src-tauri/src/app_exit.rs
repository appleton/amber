use std::{
    collections::HashSet,
    sync::{
        atomic::{AtomicU64, Ordering},
        Mutex,
    },
    time::Duration,
};

use tauri::{AppHandle, Emitter, Manager, State, WebviewWindow};
use tokio::sync::{oneshot, MutexGuard};

const CONFIRM_EXIT_EVENT: &str = "camber:confirm-app-exit";

#[derive(Default)]
pub struct AppExitState {
    exit: tokio::sync::Mutex<()>,
    windows: Mutex<HashSet<String>>,
    next_request: AtomicU64,
    reply: Mutex<Option<(String, u64, oneshot::Sender<bool>)>>,
}

/// Ask each editor window in turn so there is only one save prompt at a time.
/// Keep the guard through install or restart so a second exit cannot interrupt it.
pub async fn confirm(app: &AppHandle) -> Result<Option<MutexGuard<'_, ()>>, String> {
    let state = app.state::<AppExitState>().inner();
    let Ok(exit) = state.exit.try_lock() else {
        return Ok(None);
    };
    let registered = state.windows.lock().unwrap().clone();
    let mut windows: Vec<_> = app
        .webview_windows()
        .into_values()
        .filter(|window| registered.contains(window.label()))
        .collect();
    windows.sort_by_key(|window| {
        (
            !window.is_focused().unwrap_or(false),
            window.label().to_string(),
        )
    });

    for window in windows {
        let request = state.next_request.fetch_add(1, Ordering::Relaxed);
        let (reply, answer) = oneshot::channel();
        *state.reply.lock().unwrap() = Some((window.label().to_string(), request, reply));
        let emitted = window.emit_to(
            tauri::EventTarget::webview_window(window.label()),
            CONFIRM_EXIT_EVENT,
            request,
        );
        let answer = match emitted {
            Ok(()) => tokio::time::timeout(Duration::from_secs(300), answer)
                .await
                .ok()
                .and_then(Result::ok),
            Err(_) => None,
        };
        state.reply.lock().unwrap().take();
        match answer {
            Some(true) => {}
            Some(false) => return Ok(None),
            None => return Err("An editor window did not respond to the save prompt.".into()),
        }
    }
    Ok(Some(exit))
}

#[tauri::command]
pub fn register_desktop_exit_handler(window: WebviewWindow, state: State<'_, AppExitState>) {
    let label = window.label().to_string();
    if !state.windows.lock().unwrap().insert(label.clone()) {
        return;
    }
    let app = window.app_handle().clone();
    window.on_window_event(move |event| {
        if matches!(event, tauri::WindowEvent::Destroyed) {
            let state = app.state::<AppExitState>();
            state.windows.lock().unwrap().remove(&label);
            let mut reply = state.reply.lock().unwrap();
            if reply
                .as_ref()
                .is_some_and(|(pending, _, _)| pending == &label)
            {
                reply.take();
            }
        }
    });
}

#[tauri::command]
pub fn respond_to_desktop_exit(
    window: WebviewWindow,
    state: State<'_, AppExitState>,
    request: u64,
    allow: bool,
) {
    let mut reply = state.reply.lock().unwrap();
    if reply
        .as_ref()
        .is_some_and(|(label, id, _)| label == window.label() && *id == request)
    {
        if let Some((_, _, reply)) = reply.take() {
            let _ = reply.send(allow);
        }
    }
}

#[tauri::command]
pub async fn restart_desktop(app: AppHandle) -> Result<(), String> {
    if let Some(_exit) = confirm(&app).await? {
        app.restart();
    }
    Ok(())
}

#[cfg(target_os = "macos")]
pub use native::install_quit_handler;

#[cfg(target_os = "macos")]
mod native {
    use std::sync::OnceLock;

    use objc2::{
        class, msg_send,
        runtime::{AnyObject, Bool, Imp, Sel},
        sel, MainThreadMarker,
    };
    use tauri::AppHandle;

    static APP: OnceLock<AppHandle> = OnceLock::new();

    pub fn install_quit_handler(app: &AppHandle) {
        if MainThreadMarker::new().is_none() || APP.set(app.clone()).is_err() {
            return;
        }
        // Tao's delegate implements applicationWillTerminate. Add the optional
        // AppKit hook that can postpone Quit while the editor prompts are open.
        unsafe {
            let app: *mut AnyObject = msg_send![class!(NSApplication), sharedApplication];
            let delegate: *mut AnyObject = msg_send![app, delegate];
            let Some(delegate) = delegate.as_ref() else {
                return;
            };
            let method = std::mem::transmute::<
                extern "C" fn(&AnyObject, Sel, &AnyObject) -> usize,
                Imp,
            >(should_terminate);
            if !objc2::ffi::class_addMethod(
                std::ptr::from_ref(delegate.class()).cast_mut(),
                sel!(applicationShouldTerminate:),
                method,
                c"Q@:@".as_ptr(),
            )
            .as_bool()
            {
                eprintln!("Unable to register the desktop quit confirmation handler");
            }
        }
    }

    extern "C" fn should_terminate(_: &AnyObject, _: Sel, _: &AnyObject) -> usize {
        let Some(app) = APP.get() else { return 1 }; // NSTerminateNow
        tauri::async_runtime::spawn(async move {
            let result = super::confirm(app).await;
            if let Err(error) = &result {
                eprintln!("Unable to quit: {error}");
            }
            let allow = matches!(result, Ok(Some(_)));
            let _ = app.run_on_main_thread(move || {
                if allow {
                    crate::shutdown_on_exit(app);
                }
                // SAFETY: AppKit requested a deferred termination reply and this runs on the main thread.
                unsafe {
                    let native: *mut AnyObject =
                        msg_send![class!(NSApplication), sharedApplication];
                    let _: () =
                        msg_send![native, replyToApplicationShouldTerminate: Bool::new(allow)];
                }
            });
        });
        2 // NSTerminateLater
    }
}
