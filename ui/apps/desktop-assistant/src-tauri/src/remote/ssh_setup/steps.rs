use super::{
    inspect::{self, Inspection, Platform},
    manifest::{install_plan, InstallPlan, Manifest},
    ssh::{self, shell_quote, Output, Ssh},
    Events, Fix, Profile, StepResult, Transport,
};
use crate::remote::{tunnel, State};
use std::{path::PathBuf, time::Duration};
use tauri::{path::BaseDirectory, AppHandle, Manager};
use tokio::{io, process::Command, time};
use uuid::Uuid;

const MANIFEST_NAME: &str = "remote-helper-runtime.json";
const SYSTEMD_UNIT: &str = include_str!(concat!(
    env!("CARGO_MANIFEST_DIR"),
    "/../../../../packaging/remote-helper/amber-helper.service"
));
const LAUNCH_AGENT: &str = include_str!(concat!(
    env!("CARGO_MANIFEST_DIR"),
    "/../../../../packaging/remote-helper/com.amber.helper-daemon.plist"
));
const HELPER_COMMAND: &str = r#"exec "$HOME/.local/bin/amber-helper" daemon "$1" --state-dir "$2""#;
const COPY_BINARY: &str = include_str!("copy-binary.sh");

type ResultStep<T> = Result<(T, StepResult), StepResult>;

pub(super) async fn setup(
    events: &Events<'_>,
    ssh: &Ssh,
    name: Option<String>,
    transport: Transport,
) -> Result<Profile, (&'static str, StepResult)> {
    events.step("connect", connect(ssh)).await?;
    let inspection = events.step("inspect", inspect(ssh, transport)).await?;
    let (platform, origin) = events
        .step("prerequisites", async {
            let connection = match transport {
                Transport::Tailscale => {
                    let (platform, fqdn) = inspection.prerequisites()?;
                    (platform, format!("https://{fqdn}:8737"))
                }
                Transport::Ssh => (inspection.platform()?, tunnel::LOOPBACK_ORIGIN.into()),
            };
            Ok((connection, StepResult::done("Server prerequisites met")))
        })
        .await?;
    events
        .step("install", install(events, ssh, &inspection, platform))
        .await?;
    let state_dir = inspection.state_dir(platform);
    events.step("profile", profile(ssh, &state_dir)).await?;
    events
        .step("agents", async { Ok(((), agents(&inspection))) })
        .await?;
    events
        .step("service", service(ssh, &inspection, platform, transport))
        .await?;
    let mut profile = Profile {
        id: Uuid::new_v4(),
        name: name.unwrap_or_else(|| {
            if super::profiles::validate_name(&inspection.hostname).is_ok() {
                inspection.hostname.clone()
            } else if transport == Transport::Ssh {
                ssh.target().into()
            } else {
                origin
                    .trim_start_matches("https://")
                    .split('.')
                    .next()
                    .unwrap_or("Amber Server")
                    .into()
            }
        }),
        url: origin,
        transport,
        ca_pem: None,
        store_id: None,
        last_connected: None,
        icon: Some(inspection.icon(platform).into()),
        color: None,
        ssh_target: Some(ssh.target().into()),
    };
    events
        .step(
            "health",
            health(
                events.app,
                ssh,
                &inspection,
                &state_dir,
                &mut profile,
                platform,
            ),
        )
        .await?;
    events
        .step("pair", pair(events.app, ssh, &state_dir, profile))
        .await
}

async fn connect(ssh: &Ssh) -> ResultStep<()> {
    let output = ssh.connect().await.map_err(StepResult::failed)?;
    if !output.success {
        return Err(connection_failure(ssh.target(), &output));
    }
    Ok(((), StepResult::done("Connected using SSH")))
}

fn connection_failure(target: &str, output: &Output) -> StepResult {
    let stderr = output.stderr.to_ascii_lowercase();
    let quoted = shell_quote(target);
    if stderr.contains("remote host identification has changed") {
        return StepResult::blocked("The server’s SSH host key changed", Fix::new(
            "Verify the new SSH host key",
            "Confirm the host key with the server administrator and update your Terminal SSH trust before trying again.",
        ).terminal(format!("ssh {quoted}"))).with_detail(output.detail());
    }
    if stderr.contains("host key verification failed")
        || stderr.contains("no host key is known")
        || stderr.contains("no matching host key fingerprint found")
    {
        return StepResult::blocked("This server’s SSH host key is not trusted yet", Fix::new(
            "Trust the server’s SSH host key",
            "Run this in Terminal once and verify and accept the server’s host key. Then check again.",
        ).terminal(format!("ssh {quoted}"))).with_detail(output.detail());
    }
    if stderr.contains("permission denied")
        || stderr.contains("authentication failed")
        || stderr.contains("no supported authentication methods")
        || stderr.contains("too many authentication failures")
    {
        return StepResult::blocked("SSH key authentication did not succeed", Fix::new(
            "Set up SSH key authentication",
            "Add your SSH key to the server from Terminal. If the key has a passphrase, load it into ssh-agent, then check again.",
        ).terminal(format!("ssh-copy-id {quoted}"))).with_detail(output.detail());
    }
    StepResult::failed("Could not connect to the server over SSH").with_detail(output.detail())
}

pub(in crate::remote) fn forward_failure(target: &str, stderr: String) -> String {
    let output = Output {
        success: false,
        stdout: String::new(),
        stderr,
        truncated: false,
    };
    let message = connection_failure(target, &output).message;
    match output
        .stderr
        .lines()
        .rev()
        .find(|line| !line.trim().is_empty())
    {
        Some(detail) => format!("SSH tunnel to {target} closed. {message}. {detail}"),
        None => format!("SSH tunnel to {target} closed. {message}."),
    }
}

async fn inspect(ssh: &Ssh, transport: Transport) -> ResultStep<Inspection> {
    let mode = match transport {
        Transport::Tailscale => "tailscale",
        Transport::Ssh => "ssh",
    };
    let output = ssh
        .script(inspect::SCRIPT, &[mode], 30)
        .await
        .map_err(StepResult::failed)?;
    if !output.success || output.truncated {
        return Err(
            StepResult::failed("Could not inspect the SSH server").with_detail(output.stderr)
        );
    }
    let inspection = inspect::parse(&output.stdout).map_err(StepResult::failed)?;
    let summary = inspection.summary();
    Ok((inspection, StepResult::done(summary)))
}

async fn install(
    events: &Events<'_>,
    ssh: &Ssh,
    host: &Inspection,
    platform: Platform,
) -> ResultStep<()> {
    let manifest = bundled_manifest(events.app)?;
    let arch = host
        .architecture()
        .ok_or_else(|| StepResult::failed("Unknown server CPU architecture"))?;
    let client_arch = match (std::env::consts::OS, std::env::consts::ARCH) {
        ("macos", "aarch64") => Some("arm64"),
        ("macos", "x86_64") => Some("amd64"),
        _ => None,
    };
    let status = match install_plan(
        &manifest,
        platform,
        arch,
        client_arch,
        host.helper_version.as_deref(),
        host.cli,
    ) {
        InstallPlan::AlreadyInstalled(version) => {
            StepResult::skipped(format!("Already installed (v{version})"))
        }
        #[cfg(debug_assertions)]
        InstallPlan::BuildFromSource => {
            let target = format!("{}-{arch}", platform.asset_os());
            let progress = |message| {
                events.send(super::Event::Step {
                    step: "install",
                    result: StepResult::new(super::Status::Running, message),
                })
            };
            progress(format!(
                "Building the Amber helper and CLI for {target} on this Mac…"
            ));
            let build = super::local_build::build(platform, arch).await?;
            progress(format!(
                "Checking and copying the {target} binaries over SSH…"
            ));
            copy_binaries(
                ssh,
                host,
                build.path().join("amber-helper"),
                build.path().join("amber"),
                None,
            )
            .await?
        }
        InstallPlan::CopySidecars => {
            copy_binaries(
                ssh,
                host,
                sidecar("amber-helper")?,
                sidecar("amber")?,
                manifest.version.as_deref(),
            )
            .await?
        }
        InstallPlan::Download { helper, cli } => {
            if !host.curl {
                let fix = match platform {
                    Platform::Linux => Fix::new("Install curl", "Install curl with the server’s package manager, then check again."),
                    Platform::Mac => Fix::new("Install curl", "Restore /usr/bin/curl or install curl on the server’s PATH, then check again."),
                };
                return Err(StepResult::blocked(
                    "curl is required to download Amber",
                    fix,
                ));
            }
            let output = ssh
                .script(
                    include_str!("install.sh"),
                    &[
                        platform.asset_os(),
                        &helper.url,
                        &helper.sha256,
                        &helper.binary,
                        &cli.url,
                        &cli.sha256,
                        &cli.binary,
                    ],
                    180,
                )
                .await
                .map_err(StepResult::failed)?;
            if !output.success {
                return Err(StepResult::failed(
                    "Could not download, verify, or install the Amber binaries",
                )
                .with_detail(output.detail()));
            }
            StepResult::done(format!(
                "Installed Amber helper and CLI (v{})",
                manifest.version.as_deref().unwrap_or_default()
            ))
        }
        InstallPlan::MissingAssets => {
            let message = if manifest.version.is_none() {
                "This build of Amber doesn't include a helper release to download. Install manually using SERVER.md.".to_owned()
            } else {
                format!(
                    "This build of Amber can't install on {}-{arch}. Install manually using SERVER.md.",
                    platform.asset_os(),
                )
            };
            return Err(StepResult::failed(message).with_fix(
                Fix::new(
                    "Install Amber manually",
                    "Follow the server installation guide to install the helper and CLI.",
                )
                .url("https://github.com/appleton/amber/blob/main/docs/remote-helper/SERVER.md"),
            ));
        }
    };
    Ok(((), status))
}

/// The helper release manifest bundled with the app. Dev builds run from
/// Cargo's target directory, where Tauri does not copy resources, so they also
/// read the copy that `download:binaries` writes into `src-tauri/binaries`.
fn bundled_manifest(app: &AppHandle) -> Result<Manifest, StepResult> {
    let mut paths: Vec<PathBuf> = app
        .path()
        .resolve(MANIFEST_NAME, BaseDirectory::Resource)
        .ok()
        .into_iter()
        .collect();
    if cfg!(debug_assertions) {
        paths.push(
            PathBuf::from(concat!(env!("CARGO_MANIFEST_DIR"), "/binaries")).join(MANIFEST_NAME),
        );
    }
    for path in &paths {
        if let Some(manifest) = Manifest::read(path).map_err(StepResult::failed)? {
            return Ok(manifest);
        }
    }
    Err(StepResult::failed(
        "This build of Amber is missing its helper release manifest, so it can't check downloads. Install manually using SERVER.md.",
    )
    .with_fix(
        Fix::new(
            "Install Amber manually",
            "Follow the server installation guide to install the helper and CLI.",
        )
        .url("https://github.com/appleton/amber/blob/main/docs/remote-helper/SERVER.md"),
    ))
}

async fn copy_binaries(
    ssh: &Ssh,
    host: &Inspection,
    helper: PathBuf,
    cli: PathBuf,
    version: Option<&str>,
) -> Result<StepResult, StepResult> {
    let (helper_hash, cli_hash) = tokio::try_join!(checksum(&helper), checksum(&cli))?;
    // Development builds can change without a version bump.
    if host.cli
        && ssh
            .script(COPY_BINARY, &["check", &helper_hash, &cli_hash], 20)
            .await
            .map_err(StepResult::failed)?
            .success
    {
        return Ok(StepResult::skipped(
            "Amber helper and CLI are already up to date",
        ));
    }
    for (name, file, hash) in [
        ("amber", cli, cli_hash),
        ("amber-helper", helper, helper_hash),
    ] {
        let output = ssh
            .upload(COPY_BINARY, &[name, &hash], &file)
            .await
            .map_err(StepResult::failed)?;
        if !output.success {
            return Err(
                StepResult::failed(format!("Could not copy the {name} binary"))
                    .with_detail(output.detail()),
            );
        }
    }
    Ok(StepResult::done(match version {
        Some(version) => format!("Copied Amber helper and CLI (v{version})"),
        None => "Copied Amber helper and CLI".into(),
    }))
}

fn sidecar(name: &str) -> Result<PathBuf, StepResult> {
    let usable = |path: &PathBuf| {
        path.metadata()
            .is_ok_and(|meta| meta.is_file() && meta.len() > 0)
    };
    let bundled = std::env::current_exe()
        .ok()
        .and_then(|exe| exe.parent().map(|directory| directory.join(name)));
    let source = bundled.filter(usable).or_else(|| {
        if cfg!(all(debug_assertions, target_os = "macos")) {
            let target = match std::env::consts::ARCH {
                "aarch64" => "aarch64-apple-darwin",
                "x86_64" => "x86_64-apple-darwin",
                _ => return None,
            };
            let binary = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
                .join("binaries")
                .join(format!("{name}-{target}"));
            Some(binary).filter(usable)
        } else {
            None
        }
    });
    source.ok_or_else(|| {
        StepResult::failed(format!("This build is missing the bundled {name} sidecar"))
    })
}

async fn checksum(file: &std::path::Path) -> Result<String, StepResult> {
    let mut command = Command::new("/usr/bin/shasum");
    command.args(["-a", "256"]).arg(file);
    let output = ssh::run(command, io::empty(), Duration::from_secs(15))
        .await
        .map_err(StepResult::failed)?;
    output
        .stdout
        .split_whitespace()
        .next()
        .filter(|hash| {
            output.success && hash.len() == 64 && hash.bytes().all(|b| b.is_ascii_hexdigit())
        })
        .map(str::to_owned)
        .ok_or_else(|| StepResult::failed("Could not verify the local binary checksum"))
}

async fn profile(ssh: &Ssh, state_dir: &str) -> ResultStep<()> {
    let script = r#"
set -eu
if [ -f "$1/assistant.json" ]; then
    printf 'CAMBER_PROFILE_SKIPPED\n'
else
    exec "$HOME/.local/bin/amber-helper" daemon init --state-dir "$1"
fi
"#;
    let output = ssh
        .script(script, &[state_dir], 25)
        .await
        .map_err(StepResult::failed)?;
    if !output.success {
        return Err(
            StepResult::failed("Could not initialise the daemon profile")
                .with_detail(output.detail()),
        );
    }
    let result = if output
        .stdout
        .lines()
        .any(|line| line == "CAMBER_PROFILE_SKIPPED")
    {
        StepResult::skipped("Daemon profile already initialised")
    } else {
        StepResult::done("Initialised the daemon profile")
    };
    Ok(((), result))
}

fn agents(host: &Inspection) -> StepResult {
    if host.agents.is_empty() {
        return StepResult::done("No agent CLIs detected on the server’s PATH")
            .with_fix(Fix::new("Install an agent on the server", "You can pair now. To start conversations, install a registry agent or configure an ACP agent on the server.")
                .url("https://github.com/appleton/amber/blob/main/docs/remote-helper/SERVER.md#profile-and-agents"));
    }
    StepResult::done(format!("Found {}", host.agents.join(", ")))
}

fn daemon_args(transport: Transport) -> Vec<String> {
    match transport {
        Transport::Tailscale => Vec::new(),
        Transport::Ssh => vec![
            "--tailscale=false".into(),
            "--listen".into(),
            format!("127.0.0.1:{}", tunnel::LOOPBACK_PORT),
        ],
    }
}

fn systemd_unit(args: &[&str]) -> String {
    const EXEC: &str = "ExecStart=%h/.local/bin/amber-helper daemon";
    if args.is_empty() {
        SYSTEMD_UNIT.into()
    } else {
        SYSTEMD_UNIT.replacen(EXEC, &format!("{EXEC} {}", args.join(" ")), 1)
    }
}

async fn service(
    ssh: &Ssh,
    host: &Inspection,
    platform: Platform,
    transport: Transport,
) -> ResultStep<()> {
    let fix = service_fix(platform);
    let args = daemon_args(transport);
    let args: Vec<_> = args.iter().map(String::as_str).collect();
    let units = (platform == Platform::Linux && host.systemd).then(|| {
        let config = if host.config_home.starts_with('/') {
            host.config_home.clone()
        } else {
            format!("{}/.config", host.home)
        };
        format!("{config}/systemd/user")
    });
    retire_camber_service(ssh, units.as_deref().unwrap_or_default()).await?;
    let output = match platform {
        Platform::Linux => {
            let Some(units) = units else {
                return background_service(ssh, host, platform, &args).await;
            };
            ssh.script(
                include_str!("linux-service.sh"),
                &[&units, &systemd_unit(&args)],
                45,
            )
            .await
        }
        Platform::Mac => {
            let mut script_args = vec![LAUNCH_AGENT];
            script_args.extend_from_slice(&args);
            ssh.script(include_str!("mac-service.sh"), &script_args, 45)
                .await
        }
    }
    .map_err(|error| StepResult::failed(error).with_fix(fix))?;
    if !output.success {
        return Err(
            StepResult::failed("Could not start the Amber daemon service")
                .with_detail(output.detail())
                .with_fix(service_fix(platform)),
        );
    }
    let result = if platform == Platform::Linux && host.linger == Some(false) {
        StepResult::done("Amber daemon service is running")
            .with_fix(Fix::new("Keep the service running after logout", "Enable lingering on the server so the user service continues running when you sign out.")
                .command("sudo loginctl enable-linger \"$USER\""))
    } else if output
        .stdout
        .lines()
        .any(|line| line == "CAMBER_SERVICE_SKIPPED")
    {
        StepResult::skipped("Amber daemon service is already running")
    } else {
        StepResult::done("Amber daemon service is running")
    };
    Ok(((), result))
}

/// Stops a daemon set up before the Amber rename (camber-helper), which would
/// otherwise compete with amber-helper for the same state directory.
async fn retire_camber_service(ssh: &Ssh, units: &str) -> Result<(), StepResult> {
    let output = ssh
        .script(include_str!("retire-camber.sh"), &[units], 45)
        .await
        .map_err(StepResult::failed)?;
    if output.success {
        return Ok(());
    }
    Err(
        StepResult::failed("Could not stop the previous Camber daemon on this server")
            .with_detail(output.detail()),
    )
}

/// Without a systemd user manager (containers, microVMs and other inits), the
/// daemon runs as a detached process that Check Again restarts after a reboot.
async fn background_service(
    ssh: &Ssh,
    host: &Inspection,
    platform: Platform,
    args: &[&str],
) -> ResultStep<()> {
    let state_dir = host.state_dir(platform);
    let mut script_args = vec![state_dir.as_str()];
    script_args.extend_from_slice(args);
    let output = ssh
        .script(include_str!("background-service.sh"), &script_args, 45)
        .await
        .map_err(|error| StepResult::failed(error).with_fix(background_log_fix()))?;
    if !output.success {
        return Err(StepResult::failed("Could not start the Amber daemon")
            .with_detail(output.detail())
            .with_fix(background_log_fix()));
    }
    let note = Fix::new(
        "Start Amber again after a restart",
        "This server has no systemd user service, so Amber runs as a background process. If the server restarts, set it up from Amber again or run this on the server.",
    )
    .copy_command(format!(
        "nohup ~/.local/bin/amber-helper daemon --state-dir {}{} >/dev/null 2>&1 &",
        shell_quote(&state_dir),
        args.iter().map(|arg| format!(" {}", shell_quote(arg))).collect::<String>(),
    ));
    let result = if output
        .stdout
        .lines()
        .any(|line| line == "CAMBER_SERVICE_SKIPPED")
    {
        StepResult::skipped("Amber daemon is already running in the background")
    } else {
        StepResult::done("Amber daemon is running in the background")
    };
    Ok(((), result.with_fix(note)))
}

fn background_log_fix() -> Fix {
    Fix::new(
        "Inspect the daemon log",
        "Run this on the server and check for startup errors.",
    )
    .command("tail -n 50 \"${XDG_STATE_HOME:-$HOME/.local/state}/amber-helper-service/daemon.log\"")
}

fn service_fix(platform: Platform) -> Fix {
    match platform {
        Platform::Linux => Fix::new("Inspect the daemon logs", "Run this on the server and check for startup errors.")
            .command("journalctl --user -u amber-helper.service -n 50"),
        Platform::Mac => Fix::new("Check the LaunchAgent in an Aqua session", "Sign in to the server’s macOS desktop as the SSH user, then check the LaunchAgent in Terminal.")
            .command("launchctl print \"gui/$(id -u)/com.amber.helper-daemon\""),
    }
}

async fn health(
    app: &AppHandle,
    ssh: &Ssh,
    host: &Inspection,
    state_dir: &str,
    profile: &mut Profile,
    platform: Platform,
) -> ResultStep<()> {
    let log_fix = || {
        if platform == Platform::Linux && !host.systemd {
            background_log_fix()
        } else {
            service_fix(platform)
        }
    };
    // The service manager can return before the daemon starts serving operator
    // requests on its Unix socket, and on first start the daemon spends tens of
    // seconds obtaining its Tailscale HTTPS certificate, during which doctor
    // requests time out.
    let deadline = time::Instant::now() + HEALTH_STARTUP_TIMEOUT;
    let doctor = loop {
        let output = ssh
            .script(HELPER_COMMAND, &["doctor", state_dir], 20)
            .await
            .map_err(|error| StepResult::failed(error).with_fix(log_fix()))?;
        if output.success {
            break output.detail();
        }
        if time::Instant::now() >= deadline || !daemon_starting(&output.stderr) {
            return Err(StepResult::failed("The daemon health check failed")
                .with_detail(output.detail())
                .with_fix(log_fix()));
        }
        time::sleep(Duration::from_millis(750)).await;
    };

    if profile.transport == Transport::Ssh {
        let output = ssh
            .script(r#"exec cat "$1/remote-access-ca.pem""#, &[state_dir], 10)
            .await
            .map_err(StepResult::failed)?;
        if !output.success || output.truncated {
            return Err(
                StepResult::failed("Could not read the daemon’s private CA certificate")
                    .with_detail(output.stderr)
                    .with_fix(log_fix()),
            );
        }
        profile.ca_pem = Some(output.stdout);
        let (client, _tunnel) = app
            .state::<State>()
            .connection(profile)
            .await
            .map_err(StepResult::failed)?;
        let deadline = time::Instant::now() + Duration::from_secs(30);
        while let Err(error) = client.check_unauthenticated().await {
            if time::Instant::now() >= deadline {
                return Err(StepResult::failed(error)
                    .with_detail(doctor)
                    .with_fix(log_fix()));
            }
            time::sleep(Duration::from_secs(1)).await;
        }
        return Ok((
            (),
            StepResult::done("Verified the daemon over SSH and HTTPS"),
        ));
    }

    let client = reqwest::Client::builder()
        .tls_backend_native()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(3))
        .build()
        .map_err(|_| StepResult::failed("Could not initialise the HTTPS health check"))?;
    let endpoint = format!("{}/api/me", profile.url);
    let healthy = time::timeout(Duration::from_secs(30), async {
        loop {
            if client
                .get(&endpoint)
                .send()
                .await
                .is_ok_and(|response| response.status() == reqwest::StatusCode::UNAUTHORIZED)
            {
                return;
            }
            time::sleep(Duration::from_secs(1)).await;
        }
    })
    .await
    .is_ok();
    if !healthy {
        return Err(StepResult::failed("This Mac could not verify the server over Tailscale")
            .with_detail(doctor)
            .with_fix(Fix::new("Check tailnet access from this Mac", "Make sure both machines are on the same tailnet, the server can obtain a Tailscale HTTPS certificate, and tailnet policy allows this Mac to reach port 8737.")
                .local_probe(endpoint)));
    }
    Ok((
        (),
        StepResult::done("Verified the daemon over Tailscale HTTPS"),
    ))
}

/// How long the health step waits for a freshly started daemon.
const HEALTH_STARTUP_TIMEOUT: Duration = Duration::from_secs(90);

/// Doctor failures that mean the daemon is still starting: its operator socket
/// is not listening yet, or it is busy obtaining its certificate.
fn daemon_starting(stderr: &str) -> bool {
    [
        "connect:",
        "context deadline exceeded",
        "Client.Timeout exceeded",
    ]
    .iter()
    .any(|needle| stderr.contains(needle))
}

async fn pair(
    app: &AppHandle,
    ssh: &Ssh,
    state_dir: &str,
    profile: Profile,
) -> ResultStep<Profile> {
    let (profile, already_paired) = super::super::enroll_profile(app, profile, async {
        let output = ssh.script(HELPER_COMMAND, &["code", state_dir], 20).await?;
        if !output.success || output.truncated {
            return Err("The daemon could not generate an enrolment code".into());
        }
        parse_code(&output.stdout).map(str::to_owned)
    })
    .await
    .map_err(StepResult::failed)?;
    let result = if already_paired {
        StepResult::skipped("This Mac is already paired with the server")
    } else {
        StepResult::done("Paired this Mac with the server")
    };
    Ok((profile, result))
}

fn parse_code(stdout: &str) -> Result<&str, String> {
    let mut candidates = stdout.lines().map(str::trim).filter(|line| {
        line.len() == 8
            && line
                .bytes()
                .all(|b| b.is_ascii_uppercase() || (b'2'..=b'7').contains(&b))
    });
    match (candidates.next(), candidates.next()) {
        (Some(code), None) => Ok(code),
        _ => Err("The daemon did not return a valid enrolment code".into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[cfg(unix)]
    #[tokio::test]
    async fn verifies_binaries_before_replacing_and_skips_matching_pairs() {
        use std::fs;
        let home = tempfile::tempdir().unwrap();
        let bin = home.path().join(".local/bin");
        let helper = home.path().join("helper");
        let cli = home.path().join("cli");
        fs::write(&helper, b"helper\0bytes").unwrap();
        fs::write(&cli, b"cli\0bytes").unwrap();
        let helper_hash = checksum(&helper).await.unwrap();
        let cli_hash = checksum(&cli).await.unwrap();
        let run = |args: &[&str], input: &std::path::Path| {
            std::process::Command::new("/bin/sh")
                .args(["-c", COPY_BINARY, "sh"])
                .args(args)
                .env("HOME", home.path())
                .stdin(fs::File::open(input).unwrap())
                .output()
                .unwrap()
                .status
                .success()
        };
        let check = || run(&["check", &helper_hash, &cli_hash], &cli);
        let marker = bin.join(".amber-helper-restart-required");
        assert!(run(&["amber", &cli_hash], &cli));
        assert!(!check());
        assert!(!marker.exists());
        assert!(run(&["amber-helper", &helper_hash], &helper));
        assert!(marker.exists());
        assert!(check());
        fs::remove_file(&marker).unwrap();
        assert!(!run(&["amber-helper", &helper_hash], &cli));
        assert!(!marker.exists());
        assert!(check());
        fs::write(bin.join("amber"), b"old").unwrap();
        assert!(!check());
    }

    #[test]
    fn health_retries_doctor_while_the_daemon_starts() {
        assert!(daemon_starting(
            "Error: Get \"http://operator/doctor\": dial unix /x/control/operator.sock: connect: no such file or directory"
        ));
        assert!(daemon_starting(
            "Error: Get \"http://operator/doctor\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)"
        ));
        assert!(!daemon_starting("Error: profile is not initialised"));
    }

    #[test]
    fn finds_the_single_base32_code_line_without_echoing_it_in_errors() {
        assert_eq!(parse_code("banner\n  AB2CD567\r\n").unwrap(), "AB2CD567");
        assert!(parse_code("banner\nAB2CD567\nABCDEFGH\n").is_err());
        assert!(parse_code("AB0CD567").is_err());
        assert!(parse_code("AB2CD567 trailing text").is_err());
        assert!(parse_code("prefix").is_err());
    }

    #[test]
    fn distinguishes_common_ssh_blockers() {
        let failure = |stderr: &str| {
            connection_failure(
                "build",
                &Output {
                    success: false,
                    stdout: String::new(),
                    stderr: stderr.into(),
                    truncated: false,
                },
            )
        };
        let auth = failure("build: Permission denied (publickey,password).");
        assert!(matches!(auth.status, super::super::Status::Blocked));
        assert_eq!(
            auth.fix.unwrap().command.as_deref(),
            Some("ssh-copy-id 'build'")
        );
        let key =
            failure("No ED25519 host key is known for build\r\nHost key verification failed.");
        assert_eq!(key.fix.unwrap().command.as_deref(), Some("ssh 'build'"));
        assert!(matches!(
            failure("Operation timed out").status,
            super::super::Status::Failed
        ));
    }

    #[cfg(unix)]
    #[test]
    fn service_retries_a_pending_restart_then_skips_when_current() {
        use std::{fs, os::unix::fs::PermissionsExt, process::Command};

        let home = tempfile::tempdir().unwrap();
        let bin = home.path().join(".local/bin");
        let unit_dir = home.path().join("test config/systemd/user");
        fs::create_dir_all(&bin).unwrap();
        fs::create_dir_all(&unit_dir).unwrap();
        fs::write(unit_dir.join("amber-helper.service"), SYSTEMD_UNIT).unwrap();
        let marker = bin.join(".amber-helper-restart-required");
        fs::write(&marker, "").unwrap();
        let systemctl = bin.join("systemctl");
        fs::write(
            &systemctl,
            r#"#!/bin/sh
case "$2" in
    is-enabled|is-active|daemon-reload) exit 0 ;;
    restart)
        printf 'restart\n'
        [ "$FAIL_RESTART" = no ]
        ;;
    show) printf 'no\n' ;;
    *) exit 2 ;;
esac
"#,
        )
        .unwrap();
        fs::set_permissions(&systemctl, fs::Permissions::from_mode(0o755)).unwrap();
        let run = |fail, unit: &str| {
            Command::new("/bin/sh")
                .args(["-c", include_str!("linux-service.sh"), "sh"])
                .arg(&unit_dir)
                .arg(unit)
                .env("HOME", home.path())
                .env("PATH", format!("{}:/usr/bin:/bin", bin.display()))
                .env("FAIL_RESTART", fail)
                .output()
                .unwrap()
        };
        assert!(!run("yes", SYSTEMD_UNIT).status.success());
        assert!(marker.exists());
        let restart = run("no", SYSTEMD_UNIT);
        assert!(restart.status.success());
        assert_eq!(restart.stdout, b"restart\n");
        assert!(!marker.exists());
        let skip = run("no", SYSTEMD_UNIT);
        assert!(skip.status.success());
        assert_eq!(skip.stdout, b"CAMBER_SERVICE_SKIPPED\n");
        let args = daemon_args(Transport::Ssh);
        let args: Vec<_> = args.iter().map(String::as_str).collect();
        let loopback_unit = systemd_unit(&args);
        assert!(loopback_unit.contains("daemon --tailscale=false --listen 127.0.0.1:18737\n"));
        assert!(!run("yes", &loopback_unit).status.success());
        assert!(marker.exists());
        assert_eq!(run("no", &loopback_unit).stdout, b"restart\n");
        assert_eq!(
            run("no", &loopback_unit).stdout,
            b"CAMBER_SERVICE_SKIPPED\n"
        );
        assert_eq!(run("no", SYSTEMD_UNIT).stdout, b"restart\n");
    }
}
