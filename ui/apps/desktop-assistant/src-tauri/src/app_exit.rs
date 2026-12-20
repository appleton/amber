use std::{
    collections::HashSet,
    sync::{
        atomic::{AtomicBool, AtomicU64, Ordering},
        Mutex,
    },
    time::Duration,
};

use tauri::{async_runtime, AppHandle, Emitter, ExitRequestApi, Manager, State, Window};
use tokio::sync::{oneshot, MutexGuard};

const CONFIRM_EXIT_EVENT: &str = "camber:confirm-app-exit";

#[derive(Default)]
pub struct AppExitState {
    exit: tokio::sync::Mutex<()>,
    shutdown_complete: AtomicBool,
    windows: Mutex<HashSet<String>>,
    next_request: AtomicU64,
    reply: Mutex<Option<(String, u64, oneshot::Sender<bool>)>>,
}

/// Ask each editor window in turn so there is only one save prompt at a time.
/// Keep the guard through install or restart so a second exit cannot interrupt it.
pub async fn confirm(app: &AppHandle) -> Result<Option<MutexGuard<'_, ()>>, String> {
    let Some(exit) = try_lock_lifecycle(app) else {
        return Ok(None);
    };
    for window in editor_windows(app) {
        match request_window(app, &window, CONFIRM_EXIT_EVENT, 300).await {
            Some(true) => {}
            result => {
                cancel_confirmation(app);
                return if result.is_none() {
                    Err("An editor window did not respond to the save prompt.".into())
                } else {
                    Ok(None)
                };
            }
        }
    }
    Ok(Some(exit))
}

pub fn cancel_confirmation(app: &AppHandle) {
    let _ = app.emit("camber:cancel-app-exit", ());
}

fn editor_windows(app: &AppHandle) -> Vec<Window> {
    let state = app.state::<AppExitState>();
    let registered = state.windows.lock().unwrap().clone();
    let mut windows: Vec<_> = app
        .windows()
        .into_values()
        .filter(|window| registered.contains(window.label()))
        .collect();
    windows.sort_by_key(|window| {
        (
            !window.is_focused().unwrap_or(false),
            window.label().to_string(),
        )
    });

    windows
}

async fn request_window(
    app: &AppHandle,
    window: &Window,
    event: &str,
    timeout: u64,
) -> Option<bool> {
    let state = app.state::<AppExitState>();
    let request = state.next_request.fetch_add(1, Ordering::Relaxed);
    let (reply, answer) = oneshot::channel();
    *state.reply.lock().unwrap() = Some((window.label().to_string(), request, reply));
    let emitted = window.emit_to(
        tauri::EventTarget::webview_window(window.label()),
        event,
        request,
    );
    let answer = match emitted {
        Ok(()) => tokio::time::timeout(Duration::from_secs(timeout), answer)
            .await
            .ok()
            .and_then(Result::ok),
        Err(_) => None,
    };
    state.reply.lock().unwrap().take();
    answer
}

#[tauri::command]
pub fn register_desktop_exit_handler(window: Window, state: State<'_, AppExitState>) {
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
    window: Window,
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

/// Serialize restarts, shutdown and explicit helper replacement.
pub fn try_lock_lifecycle(app: &AppHandle) -> Option<MutexGuard<'_, ()>> {
    let state = app.state::<AppExitState>().inner();
    let guard = state.exit.try_lock().ok()?;
    (!state.shutdown_complete.load(Ordering::Acquire)).then_some(guard)
}

#[tauri::command]
pub async fn restart_desktop(app: AppHandle) -> Result<bool, String> {
    let Some(_exit) = confirm(&app).await? else {
        return Ok(false);
    };
    restart(&app).await;
    Ok(true)
}

/// Call with the exit guard held. Tauri restart events cannot be deferred, so
/// finish cleanup before asking Tauri to restart.
pub async fn restart(app: &AppHandle) {
    finish_shutdown(app).await;
    app.request_restart();
}

pub fn on_exit_requested(app: &AppHandle, code: Option<i32>, api: ExitRequestApi) {
    if app
        .state::<AppExitState>()
        .shutdown_complete
        .load(Ordering::Acquire)
    {
        return;
    }

    // Closing the last window can request exit without passing through Quit.
    // Return from the event callback before waiting for the helper.
    api.prevent_exit();
    let app = app.clone();
    async_runtime::spawn(async move {
        let state = app.state::<AppExitState>().inner();
        let _exit = state.exit.lock().await;
        if !state.shutdown_complete.load(Ordering::Acquire) {
            finish_shutdown(&app).await;
            app.exit(code.unwrap_or(0));
        }
    });
}

async fn finish_shutdown(app: &AppHandle) {
    // No editor may be released until every window has approved exit and
    // any update has succeeded. Keep the transport alive through cleanup.
    for window in editor_windows(app) {
        request_window(app, &window, "camber:release-app-editors", 5).await;
    }
    app.state::<crate::remote::State>().shutdown();
    app.state::<crate::control::ControlState>().shutdown();
    app.state::<crate::helper::HelperState>().shutdown().await;
    app.state::<AppExitState>()
        .shutdown_complete
        .store(true, Ordering::Release);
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
            let exit = result.ok().flatten();
            let allow = exit.is_some();
            if allow {
                super::finish_shutdown(app).await;
            }
            let _ = app.run_on_main_thread(move || {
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
