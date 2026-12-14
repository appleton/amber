mod config;
mod inspect;
#[cfg(debug_assertions)]
mod local_build;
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
    fixes: HashMap<&'static str, Fix>,
}

impl SetupState {
    // Retain only commands actually offered by the latest attempt for this target.
    // The webview never supplies a command string or a destination to Run.
    fn progress(&self, target: &str, id: Uuid, event: &Event) {
        let mut active = self.0.lock().unwrap();
        let Some(setup) = active.get_mut(target).filter(|setup| setup.id == id) else {
            return;
        };
        if let Event::Step { step, result } = event {
            if let Some(fix) = result.fix.as_deref().filter(|fix| fix.command.is_some()) {
                setup.fixes.insert(step, fix.clone());
            }
            if !matches!(result.status, Status::Blocked | Status::Failed) {
                return;
            }
        }
        // Release the target before the UI can start a retry.
        if setup.fixes.is_empty() || matches!(event, Event::Cancelled) {
            active.remove(target);
        } else {
            setup.cancel = None;
        }
    }

    fn start_fix(
        &self,
        id: Uuid,
        step: &str,
        cancel: oneshot::Sender<()>,
    ) -> Result<(String, Fix), String> {
        let mut active = self.0.lock().unwrap();
        let (target, setup) = active
            .iter_mut()
            .find(|(_, setup)| setup.id == id)
            .ok_or("This setup has expired. Check again.")?;
        if setup.cancel.is_some() {
            return Err("Setup is already running for this SSH target".into());
        }
        let fix = setup
            .fixes
            .get(step)
            .ok_or("No command for this setup step")?
            .clone();
        setup.cancel = Some(cancel);
        Ok((target.clone(), fix))
    }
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
        if active
            .get(&ssh_target)
            .is_some_and(|setup| setup.cancel.is_some())
        {
            return Err("Setup is already running for this SSH target".into());
        }
        active.insert(
            ssh_target.clone(),
            ActiveSetup {
                id,
                cancel: Some(cancel),
                fixes: HashMap::new(),
            },
        );
    }
    tauri::async_runtime::spawn(async move {
        let events = Events {
            app: &app,
            id,
            target: &ssh_target,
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
        if let Some(target) = active
            .iter()
            .find(|(_, setup)| setup.id == id)
            .map(|(target, _)| target.clone())
        {
            if let Some(cancel) = active.remove(&target).and_then(|setup| setup.cancel) {
                let _ = cancel.send(());
            }
        }
    }
    Ok(())
}

#[tauri::command]
pub(crate) async fn run_remote_host_setup_fix(
    state: State<'_, SetupState>,
    webview: Webview,
    setup_id: Uuid,
    step: String,
    on_output: Channel<String>,
) -> Result<(), String> {
    require_local_webview(&webview)?;
    let (cancel, cancelled) = oneshot::channel();
    let (target, fix) = state.start_fix(setup_id, &step, cancel)?;
    let result = tokio::select! {
        biased;
        _ = cancelled => Err("Command stopped".into()),
        result = fix.run(&target, &on_output) => result,
    };
    let mut active = state.0.lock().unwrap();
    if let Some(setup) = active.get_mut(&target).filter(|setup| setup.id == setup_id) {
        setup.cancel = None;
    }
    result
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

#[derive(Debug, Clone)]
enum Runner {
    Host,
    Terminal,
    LocalProbe(String),
}

#[derive(Debug, Clone, Serialize)]
struct Fix {
    title: &'static str,
    text: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    command: Option<String>,
    #[serde(rename = "copyCommand", skip_serializing_if = "Option::is_none")]
    copy_command: Option<String>,
    #[serde(skip)]
    runner: Runner,
    #[serde(skip_serializing_if = "Option::is_none")]
    url: Option<String>,
}

impl Fix {
    fn new(title: &'static str, text: &'static str) -> Self {
        Self {
            title,
            text,
            command: None,
            copy_command: None,
            runner: Runner::Host,
            url: None,
        }
    }
    fn command(mut self, command: impl Into<String>) -> Self {
        self.command = Some(command.into());
        self
    }
    fn copy_command(mut self, command: String) -> Self {
        self.copy_command = Some(command);
        self
    }
    fn terminal(mut self, command: String) -> Self {
        self.runner = Runner::Terminal;
        self.command(command)
    }
    fn local_probe(mut self, endpoint: String) -> Self {
        let command = format!("curl -i {}", ssh::shell_quote(&endpoint));
        self.runner = Runner::LocalProbe(endpoint);
        self.command(command)
    }

    async fn run(&self, target: &str, output: &Channel<String>) -> Result<(), String> {
        let command = self.command.as_deref().ok_or("Missing setup command")?;
        let process = match &self.runner {
            Runner::Host => ssh::fix_command(target, command),
            Runner::LocalProbe(endpoint) => {
                let mut curl = tokio::process::Command::new("/usr/bin/curl");
                curl.args(["-i", "--", endpoint]);
                curl
            }
            Runner::Terminal => {
                // Trust and key enrolment need a local, interactive SSH prompt.
                crate::desktop_openers::open_command_in_terminal(command)?;
                let _ = output.send("Continue in Terminal on this Mac.\n".into());
                return Ok(());
            }
        };
        ssh::stream(process, |chunk| {
            let _ = output.send(chunk);
        })
        .await
    }
    fn url(mut self, url: impl Into<String>) -> Self {
        self.url = Some(url.into());
        self
    }
}

struct Events<'a> {
    app: &'a AppHandle,
    id: Uuid,
    target: &'a str,
    on_event: Channel<Progress>,
}

impl Events<'_> {
    fn send(&self, event: Event) {
        self.app
            .state::<SetupState>()
            .progress(self.target, self.id, &event);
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
    fn runs_only_the_offered_command_for_the_original_attempt_and_target() {
        let state = SetupState::default();
        let id = Uuid::new_v4();
        let sender = || oneshot::channel().0;
        state.0.lock().unwrap().insert(
            "build".into(),
            ActiveSetup {
                id,
                cancel: Some(sender()),
                fixes: HashMap::new(),
            },
        );
        assert!(state.start_fix(id, "prerequisites", sender()).is_err());
        state.progress(
            "build",
            id,
            &Event::Step {
                step: "prerequisites",
                result: StepResult::blocked(
                    "Missing",
                    Fix::new("Install", "").command("echo hello"),
                ),
            },
        );
        assert!(state
            .start_fix(Uuid::new_v4(), "prerequisites", sender())
            .is_err());
        assert!(state.start_fix(id, "other", sender()).is_err());
        let (target, fix) = state.start_fix(id, "prerequisites", sender()).unwrap();
        assert_eq!(target, "build");
        assert_eq!(fix.command.as_deref(), Some("echo hello"));
        assert!(matches!(fix.runner, Runner::Host));
        assert!(state.start_fix(id, "prerequisites", sender()).is_err());
    }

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
