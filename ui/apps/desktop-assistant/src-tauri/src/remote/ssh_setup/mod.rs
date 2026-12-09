mod config;
mod inspect;
mod manifest;
pub(super) mod ssh;
pub(super) mod steps;

use super::{is_remote, profiles, Profile, Transport};
use serde::Serialize;
use std::{collections::HashMap, future::Future, sync::Mutex};
use tauri::{ipc::Channel, AppHandle, Manager, State, Webview};
use tokio::sync::oneshot;
use uuid::Uuid;

#[derive(Default)]
pub(crate) struct SetupState(Mutex<HashMap<String, ActiveSetup>>);

struct ActiveSetup {
    id: Uuid,
    cancel: Option<oneshot::Sender<()>>,
}

#[tauri::command]
pub(crate) async fn list_ssh_hosts(
    app: AppHandle,
    webview: Webview,
) -> Result<Vec<config::SshHost>, String> {
    require_local_webview(&webview)?;
    let Ok(home) = app.path().home_dir() else {
        return Ok(Vec::new());
    };
    let aliases = {
        let home = home.clone();
        tauri::async_runtime::spawn_blocking(move || config::aliases(&home))
            .await
            .unwrap_or_default()
    };
    Ok(futures_util::future::join_all(
        aliases
            .into_iter()
            .map(|alias| config::resolve(alias, &home)),
    )
    .await)
}

#[tauri::command]
pub(crate) fn start_remote_host_setup(
    app: AppHandle,
    state: State<'_, SetupState>,
    webview: Webview,
    ssh_target: String,
    name: Option<String>,
    transport: Option<Transport>,
    on_event: Channel<Progress>,
) -> Result<String, String> {
    require_local_webview(&webview)?;
    ssh::validate_target(&ssh_target)?;
    let transport = transport.unwrap_or_default();
    let name = name
        .as_deref()
        .map(profiles::validate_name)
        .transpose()?
        .map(str::to_owned);
    let id = Uuid::new_v4();
    let (cancel, cancelled) = oneshot::channel();
    {
        let mut active = state.0.lock().unwrap();
        if active.contains_key(&ssh_target) {
            return Err("Setup is already running for this SSH target".into());
        }
        active.insert(
            ssh_target.clone(),
            ActiveSetup {
                id,
                cancel: Some(cancel),
            },
        );
    }
    tauri::async_runtime::spawn(async move {
        let events = Events {
            app: &app,
            id,
            on_event,
        };
        let result = match ssh::Ssh::new(ssh_target.clone()) {
            Ok(ssh) => {
                let result = tokio::select! {
                    biased;
                    _ = cancelled => Event::Cancelled,
                    result = steps::setup(&events, &ssh, name, transport) => match result {
                        Ok(host) => Event::Finished { host },
                        Err((step, result)) => Event::Step { step, result },
                    },
                };
                // The select drops the running step (and its child) on cancel.
                // A backgrounded OpenSSH master has a separate lifetime.
                ssh.close().await;
                result
            }
            Err(message) => Event::Error { message },
        };
        // Release the target before the UI can start a retry.
        let state = app.state::<SetupState>();
        state.0.lock().unwrap().remove(&ssh_target);
        events.send(result);
    });
    Ok(id.to_string())
}

#[tauri::command]
pub(crate) fn cancel_remote_host_setup(
    state: State<'_, SetupState>,
    webview: Webview,
    setup_id: String,
) -> Result<(), String> {
    require_local_webview(&webview)?;
    if let Ok(id) = Uuid::parse_str(&setup_id) {
        let mut active = state.0.lock().unwrap();
        if let Some(cancel) = active
            .values_mut()
            .find(|setup| setup.id == id)
            .and_then(|setup| setup.cancel.take())
        {
            let _ = cancel.send(());
        }
    }
    Ok(())
}

fn require_local_webview(webview: &Webview) -> Result<(), String> {
    if is_remote(webview.label()) {
        return Err("This operation requires a local window".into());
    }
    Ok(())
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct Progress {
    setup_id: Uuid,
    #[serde(flatten)]
    event: Event,
}

#[derive(Serialize)]
#[serde(tag = "kind", rename_all = "lowercase")]
enum Event {
    Step {
        step: &'static str,
        #[serde(flatten)]
        result: StepResult,
    },
    Finished {
        host: Profile,
    },
    Error {
        message: String,
    },
    Cancelled,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "lowercase")]
enum Status {
    Running,
    Done,
    Skipped,
    Failed,
    Blocked,
}

#[derive(Debug, Serialize)]
struct StepResult {
    status: Status,
    #[serde(skip_serializing_if = "String::is_empty")]
    message: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    detail: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    fix: Option<Box<Fix>>,
}

impl StepResult {
    fn new(status: Status, message: impl Into<String>) -> Self {
        Self {
            status,
            message: message.into(),
            detail: None,
            fix: None,
        }
    }
    fn done(message: impl Into<String>) -> Self {
        Self::new(Status::Done, message)
    }
    fn skipped(message: impl Into<String>) -> Self {
        Self::new(Status::Skipped, message)
    }
    fn failed(message: impl Into<String>) -> Self {
        Self::new(Status::Failed, message)
    }
    fn blocked(message: impl Into<String>, fix: Fix) -> Self {
        Self::new(Status::Blocked, message).with_fix(fix)
    }
    fn with_detail(mut self, mut detail: String) -> Self {
        const DETAIL_LIMIT: usize = 16 * 1024;
        if detail.len() > DETAIL_LIMIT {
            detail.truncate(detail.floor_char_boundary(DETAIL_LIMIT));
            detail.push_str("\n…");
        }
        if !detail.is_empty() {
            self.detail = Some(detail);
        }
        self
    }
    fn with_fix(mut self, fix: Fix) -> Self {
        self.fix = Some(Box::new(fix));
        self
    }
}

#[derive(Debug, Serialize)]
struct Fix {
    title: &'static str,
    text: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    command: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    url: Option<String>,
}

impl Fix {
    fn new(title: &'static str, text: &'static str) -> Self {
        Self {
            title,
            text,
            command: None,
            url: None,
        }
    }
    fn command(mut self, command: impl Into<String>) -> Self {
        self.command = Some(command.into());
        self
    }
    fn url(mut self, url: impl Into<String>) -> Self {
        self.url = Some(url.into());
        self
    }
}

struct Events<'a> {
    app: &'a AppHandle,
    id: Uuid,
    on_event: Channel<Progress>,
}

impl Events<'_> {
    fn send(&self, event: Event) {
        let _ = self.on_event.send(Progress {
            setup_id: self.id,
            event,
        });
    }

    async fn step<T>(
        &self,
        step: &'static str,
        execute: impl Future<Output = Result<(T, StepResult), StepResult>>,
    ) -> Result<T, (&'static str, StepResult)> {
        self.send(Event::Step {
            step,
            result: StepResult::new(Status::Running, ""),
        });
        let (value, result) = execute.await.map_err(|result| (step, result))?;
        self.send(Event::Step { step, result });
        Ok(value)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::{json, to_value};

    #[test]
    fn progress_payload_uses_the_wizard_contract() {
        let id = Uuid::new_v4();
        let value = |event| {
            to_value(Progress {
                setup_id: id,
                event,
            })
            .unwrap()
        };
        assert_eq!(
            value(Event::Step {
                step: "connect",
                result: StepResult::new(Status::Running, "")
            }),
            json!({"setupId":id,"kind":"step","step":"connect","status":"running"})
        );
        assert_eq!(
            value(Event::Step {
                step: "prerequisites",
                result: StepResult::blocked(
                    "Tailscale is signed out",
                    Fix::new("Sign in", "Sign in on the server").command("sudo tailscale up")
                ),
            }),
            json!({
                "setupId":id,"kind":"step","step":"prerequisites","status":"blocked","message":"Tailscale is signed out",
                "fix":{"title":"Sign in","text":"Sign in on the server","command":"sudo tailscale up"}
            })
        );
        let host = Profile {
            id,
            name: "Build".into(),
            url: "https://build.tailnet.ts.net:8737".into(),
            transport: Transport::Tailscale,
            ca_pem: None,
            store_id: None,
            last_connected: None,
            icon: Some("server".into()),
            color: None,
            ssh_target: Some("build".into()),
        };
        assert_eq!(
            value(Event::Finished { host }),
            json!({
                "setupId":id,"kind":"finished","host":{
                    "id":id,"name":"Build","url":"https://build.tailnet.ts.net:8737","caPem":null,
                    "storeId":null,"lastConnected":null,"icon":"server","sshTarget":"build","transport":"tailscale"
                }
            })
        );
        assert_eq!(
            value(Event::Cancelled),
            json!({"setupId":id,"kind":"cancelled"})
        );
        assert_eq!(
            value(Event::Error {
                message: "Unexpected failure".into()
            }),
            json!({"setupId":id,"kind":"error","message":"Unexpected failure"})
        );
    }
}
