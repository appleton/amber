use super::{Fix, StepResult};
use serde::Deserialize;

pub(super) const SCRIPT: &str = include_str!("inspect.sh");

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Platform {
    Linux,
    Mac,
}

impl Platform {
    pub fn asset_os(self) -> &'static str {
        match self {
            Self::Linux => "linux",
            Self::Mac => "darwin",
        }
    }
}

#[derive(Debug, Default)]
pub(super) struct Inspection {
    pub os: String,
    pub arch: String,
    pub home: String,
    pub shell: String,
    pub hostname: String,
    pub helper_version: Option<String>,
    pub cli: bool,
    pub curl: bool,
    pub os_id: String,
    pub nixos: bool,
    pub musl: bool,
    pub glibc: Option<(u32, u32)>,
    /// A systemd user manager is available for the daemon's service.
    pub systemd: bool,
    /// systemd is the system's init, so it can manage tailscaled.
    pub init_systemd: bool,
    pub linger: Option<bool>,
    pub state_home: String,
    pub legacy_state_dir: String,
    pub config_home: String,
    pub mac_version: String,
    pub model: String,
    pub tailscale: bool,
    /// Whether `tailscale status` reached the tailscaled daemon.
    pub tailscaled: bool,
    pub tailscale_status: TailscaleStatus,
    pub agents: Vec<String>,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
pub(super) struct TailscaleStatus {
    backend_state: String,
    #[serde(rename = "AuthURL")]
    auth_url: String,
    #[serde(rename = "Self")]
    node: Option<TailscaleNode>,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct TailscaleNode {
    #[serde(rename = "DNSName")]
    dns_name: String,
    #[serde(rename = "TailscaleIPs")]
    tailscale_ips: Option<Vec<std::net::IpAddr>>,
}

/// `--operator` lets the server account run `tailscale cert` for the daemon.
const TAILSCALE_UP: &str = "sudo tailscale up --operator=\"$USER\"";

impl Inspection {
    /// Starts tailscaled through systemd when it is the init system, otherwise
    /// as a detached root process, which does not survive a reboot.
    fn start_tailscaled(&self) -> &'static str {
        if self.init_systemd {
            "sudo systemctl enable --now tailscaled"
        } else {
            "sudo sh -c 'nohup tailscaled >/var/log/tailscaled.log 2>&1 &'"
        }
    }

    pub fn architecture(&self) -> Option<&'static str> {
        match self.arch.as_str() {
            "x86_64" | "amd64" => Some("amd64"),
            "aarch64" | "arm64" => Some("arm64"),
            _ => None,
        }
    }

    pub fn platform(&self) -> Result<Platform, StepResult> {
        let platform = match self.os.as_str() {
            "Linux" => Platform::Linux,
            "Darwin" => Platform::Mac,
            other => {
                return Err(StepResult::failed(format!(
                    "Unsupported operating system: {other}"
                )))
            }
        };
        if self.architecture().is_none() {
            return Err(StepResult::failed(format!(
                "Unsupported CPU architecture: {}",
                self.arch
            )));
        }
        if platform == Platform::Linux {
            if self.nixos || self.os_id == "nixos" {
                return Err(StepResult::failed(
                    "NixOS is unsupported by the packaged Linux helper",
                ));
            }
            if self.musl || self.os_id == "alpine" {
                return Err(StepResult::failed(
                    "This Linux host uses musl. Amber requires glibc 2.31 or newer.",
                ));
            }
            match self.glibc {
                Some(version) if version >= (2, 31) => {}
                Some((major, minor)) => {
                    return Err(StepResult::failed(format!(
                        "Found glibc {major}.{minor}. Amber requires glibc 2.31 or newer."
                    )))
                }
                None => {
                    return Err(StepResult::failed(
                        "Could not find glibc 2.31 or newer on this Linux host",
                    ))
                }
            }
        }
        Ok(platform)
    }

    pub fn prerequisites(&self) -> Result<(Platform, &str), StepResult> {
        let platform = self.platform()?;
        if !self.tailscale {
            let fix = match platform {
                Platform::Linux => Fix::new(
                    "Install Tailscale",
                    "Run these commands on the server and follow the sign-in link in the output. Amber will check the connection automatically.",
                )
                .command(format!(
                    "curl -fsSL https://tailscale.com/install.sh | sh\n{}\n{TAILSCALE_UP}",
                    self.start_tailscaled()
                )),
                Platform::Mac => Fix::new(
                    "Install Tailscale",
                    "Install and sign in to Tailscale on the server, then check again.",
                )
                .url("https://tailscale.com/download/mac"),
            };
            return Err(StepResult::blocked(
                "Tailscale is required on the server",
                fix,
            ));
        }
        if !self.tailscaled {
            // `tailscale up` needs the daemon, so starting it comes first.
            let fix = match platform {
                Platform::Linux if self.init_systemd => Fix::new(
                    "Start Tailscale",
                    "Run these commands to start the Tailscale service. If a sign-in link appears, follow it to connect the server.",
                )
                .command(format!("{}\n{TAILSCALE_UP}", self.start_tailscaled())),
                Platform::Linux => Fix::new(
                    "Start Tailscale",
                    "This server has no systemd. Run these commands to start tailscaled directly and follow any sign-in link in the output.",
                )
                .command(format!("{}\n{TAILSCALE_UP}", self.start_tailscaled())),
                Platform::Mac => Fix::new(
                    "Open Tailscale",
                    "Tailscale is installed but not running. Open the Tailscale app on the server and sign in, then check again.",
                )
                .command("open -a Tailscale"),
            };
            return Err(StepResult::blocked(
                "Tailscale is not running on the server",
                fix,
            ));
        }
        let status = &self.tailscale_status;
        if status.backend_state != "Running" {
            let mut fix = Fix::new(
                "Connect the server to Tailscale",
                "Follow the Tailscale sign-in link to connect the server to your tailnet.",
            );
            if reqwest::Url::parse(&status.auth_url).is_ok_and(|url| {
                url.scheme() == "https"
                    && url.host().is_some()
                    && url.username().is_empty()
                    && url.password().is_none()
            }) {
                fix = fix.url(&status.auth_url);
            } else {
                fix = fix.command(TAILSCALE_UP);
            }
            return Err(StepResult::blocked(
                "Tailscale is not connected on the server",
                fix,
            ));
        }
        let fqdn = status
            .node
            .as_ref()
            .map_or("", |node| node.dns_name.trim_end_matches('.'));
        if !is_magic_dns_name(fqdn) {
            return Err(StepResult::blocked("The server has no Tailscale MagicDNS name", Fix::new(
                "Enable MagicDNS and HTTPS certificates",
                "Enable MagicDNS and HTTPS certificates in the Tailscale admin console, then check again.",
            ).url("https://login.tailscale.com/admin/dns")));
        }
        Ok((platform, fqdn))
    }

    pub fn summary(&self) -> String {
        let mut text = format!("{} {}", self.os, self.arch);
        if !self.mac_version.is_empty() {
            text = format!("macOS {} ({})", self.mac_version, self.arch);
        } else if !self.os_id.is_empty() {
            text.push_str(&format!(" ({})", self.os_id));
        }
        if let Some((major, minor)) = self.glibc {
            text.push_str(&format!(", glibc {major}.{minor}"));
        }
        if let Some(ips) = self
            .tailscale_status
            .node
            .as_ref()
            .and_then(|node| node.tailscale_ips.as_ref())
        {
            text.push_str(&format!(", {} Tailscale address(es)", ips.len()));
        }
        text
    }

    pub fn state_dir(&self, platform: Platform) -> String {
        if !self.legacy_state_dir.is_empty() {
            return self.legacy_state_dir.clone();
        }
        match platform {
            Platform::Mac => format!(
                "{}/Library/Application Support/Amber Helper Daemon",
                self.home
            ),
            Platform::Linux if self.state_home.starts_with('/') => {
                format!("{}/amber-helper-daemon", self.state_home)
            }
            Platform::Linux => format!("{}/.local/state/amber-helper-daemon", self.home),
        }
    }

    pub fn icon(&self, platform: Platform) -> &'static str {
        if platform == Platform::Linux {
            "server"
        } else if self.model.starts_with("Macmini") {
            "mac-mini"
        } else if ["Mac13,", "Mac14,", "MacStudio"]
            .iter()
            .any(|prefix| self.model.starts_with(prefix))
        {
            "mac-studio"
        } else if self.model.starts_with("MacBook") {
            "laptop"
        } else {
            "desktop"
        }
    }
}

pub(super) fn parse(stdout: &str) -> Result<Inspection, String> {
    let bad = || "Could not read the server inspection report".to_owned();
    let (_, report) = stdout
        .split_once("AMBER_SSH_INSPECT_V1\0")
        .ok_or_else(bad)?;
    let (report, _) = report
        .split_once("AMBER_SSH_INSPECT_END\0")
        .ok_or_else(bad)?;
    let mut fields = report.split_terminator('\0');
    let mut out = Inspection::default();
    while let Some(key) = fields.next() {
        let value = fields.next().ok_or_else(bad)?;
        match key {
            "os" => out.os = value.into(),
            "arch" => out.arch = value.into(),
            "home" => out.home = value.into(),
            "shell" => out.shell = value.into(),
            "hostname" => out.hostname = value.into(),
            "helper" => out.helper_version = helper_version(value),
            "cli" => out.cli = value == "yes",
            "curl" => out.curl = value == "yes",
            "os_id" => out.os_id = value.into(),
            "nixos" => out.nixos = value == "yes",
            "libc" => {
                out.musl = value.to_ascii_lowercase().contains("musl");
                if !out.musl {
                    out.glibc = libc_version(value);
                }
            }
            "systemd" => out.systemd = value == "yes",
            "init_systemd" => out.init_systemd = value == "yes",
            "linger" => {
                out.linger = match value.trim() {
                    "Linger=yes" => Some(true),
                    "Linger=no" => Some(false),
                    _ => None,
                }
            }
            "legacy_state_dir" => out.legacy_state_dir = value.to_owned(),
            "state_home" => out.state_home = value.into(),
            "config_home" => out.config_home = value.into(),
            "mac_version" => out.mac_version = value.into(),
            "model" => out.model = value.into(),
            "tailscale" => out.tailscale = value == "yes",
            "tailscale_status" => {
                out.tailscaled = !value.trim().is_empty();
                out.tailscale_status = serde_json::from_str(value).unwrap_or_default();
            }
            "agent" => out.agents.push(value.into()),
            _ => {}
        }
    }
    if out.os.is_empty() || out.arch.is_empty() || !out.home.starts_with('/') {
        return Err(bad());
    }
    Ok(out)
}

pub(super) fn helper_version(output: &str) -> Option<String> {
    for line in output.lines().map(str::trim) {
        // Released helpers emit this field at startup, including for releases
        // whose Cobra root does not have a dedicated version subcommand.
        let candidate = if line.contains("msg=amber-helper") || line.contains("msg=camber-helper") {
            line.split_once(" version=\"")
                .map_or("", |(_, version)| version)
        } else {
            line.strip_prefix("amber-helper ")
                .or_else(|| line.strip_prefix("camber-helper "))
                .unwrap_or(line)
        };
        let version = candidate.split_whitespace().next().unwrap_or_default();
        let version = version.strip_prefix("helper/").unwrap_or(version);
        let version = version.strip_prefix('v').unwrap_or(version);
        if semver::Version::parse(version).is_ok() {
            return Some(version.to_owned());
        }
    }
    None
}

fn libc_version(output: &str) -> Option<(u32, u32)> {
    let line = output.lines().next()?;
    if !line.to_ascii_lowercase().contains("glibc")
        && !line.contains("GNU libc")
        && !line.contains("GNU C Library")
        && !line.starts_with("ldd (")
    {
        return None;
    }
    let mut parts = line.split_whitespace().last()?.split('.');
    Some((parts.next()?.parse().ok()?, parts.next()?.parse().ok()?))
}

fn is_magic_dns_name(name: &str) -> bool {
    name.len() <= 253
        && name.ends_with(".ts.net")
        && name.split('.').all(|label| {
            !label.is_empty()
                && label.len() <= 63
                && !label.starts_with('-')
                && !label.ends_with('-')
                && label
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b == b'-')
        })
}

#[cfg(test)]
mod tests {
    use super::*;

    const RUNNING: &str = r#"{"BackendState":"Running","Self":{"DNSName":"dev.tailnet.ts.net.","TailscaleIPs":["100.64.0.1","fd7a:115c:a1e0::1"]}}"#;

    fn fixture(os: &str, arch: &str, fields: &[(&str, &str)]) -> Inspection {
        let mut input = format!("login banner\nAMBER_SSH_INSPECT_V1\0os\0{os}\0arch\0{arch}\0home\0/home/ops\0shell\0/bin/zsh\0");
        for (key, value) in fields {
            input.push_str(&format!("{key}\0{value}\0"));
        }
        input.push_str("AMBER_SSH_INSPECT_END\0");
        parse(&input).unwrap()
    }

    #[test]
    fn parses_linux_report_and_helper_startup_log() {
        let linux = fixture("Linux", "x86_64", &[
            ("os_id", "debian"), ("libc", "glibc 2.31"), ("systemd", "yes"),
            ("linger", "Linger=no"), ("curl", "yes"), ("cli", "yes"),
            ("agent", "codex"), ("agent", "claude-agent-acp"), ("tailscale", "yes"),
            ("tailscale_status", RUNNING), ("hostname", "dev"),
            ("helper", "time=2026-12-08T17:00:00Z level=INFO msg=amber-helper version=\"0.0.434 (b4d) 20261208\" pid=1\nError: unknown command"),
            ("state_home", "/disk/state"), ("config_home", "/disk/config"),
        ]);
        assert_eq!(
            linux.prerequisites().unwrap(),
            (Platform::Linux, "dev.tailnet.ts.net")
        );
        assert_eq!(linux.architecture(), Some("amd64"));
        assert_eq!(linux.shell, "/bin/zsh");
        assert_eq!(linux.hostname, "dev");
        assert_eq!(linux.helper_version.as_deref(), Some("0.0.434"));
        assert!(linux.cli && linux.curl && linux.systemd);
        assert_eq!(linux.linger, Some(false));
        assert_eq!(linux.agents, ["codex", "claude-agent-acp"]);
        assert_eq!(
            linux.state_dir(Platform::Linux),
            "/disk/state/amber-helper-daemon"
        );
        assert!(parse("login banner only").is_err());
    }

    #[test]
    fn linux_prerequisites_reject_alpine_nixos_and_old_glibc() {
        for (fields, expected) in [
            (
                vec![
                    ("os_id", "alpine"),
                    ("libc", "musl libc (x86_64)\nVersion 1.2.4"),
                ],
                "musl",
            ),
            (vec![("nixos", "yes"), ("libc", "glibc 2.40")], "NixOS"),
            (
                vec![("libc", "ldd (Debian GLIBC 2.28-10) 2.28\nCopyright")],
                "2.28",
            ),
            (vec![("libc", "")], "Could not find glibc"),
        ] {
            let inspection = fixture("Linux", "x86_64", &fields);
            assert!(inspection
                .prerequisites()
                .unwrap_err()
                .message
                .contains(expected));
        }
    }

    #[test]
    fn parses_mac_report_and_selects_icons() {
        let mut mac = fixture(
            "Darwin",
            "arm64",
            &[
                ("mac_version", "15.7.1"),
                ("model", "Macmini9,1"),
                ("tailscale", "yes"),
                ("tailscale_status", RUNNING),
                ("helper", "amber-helper v0.0.434"),
            ],
        );
        assert_eq!(mac.prerequisites().unwrap().0, Platform::Mac);
        assert_eq!(mac.architecture(), Some("arm64"));
        assert_eq!(mac.helper_version.as_deref(), Some("0.0.434"));
        for (model, icon) in [
            ("Macmini9,1", "mac-mini"),
            ("Mac13,1", "mac-studio"),
            ("Mac14,14", "mac-studio"),
            ("MacStudio", "mac-studio"),
            ("MacBookPro18,1", "laptop"),
            ("iMac18,3", "desktop"),
        ] {
            mac.model = model.into();
            assert_eq!(mac.icon(Platform::Mac), icon);
            assert_eq!(mac.icon(Platform::Linux), "server");
        }
    }

    #[test]
    fn prerequisites_return_actionable_tailscale_blocks() {
        let missing = fixture("Darwin", "x86_64", &[])
            .prerequisites()
            .unwrap_err();
        assert_eq!(
            missing.fix.unwrap().url.as_deref(),
            Some("https://tailscale.com/download/mac")
        );
        let login = fixture("Darwin", "arm64", &[
            ("tailscale", "yes"),
            ("tailscale_status", r#"{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/test","Self":null}"#),
        ]).prerequisites().unwrap_err();
        assert_eq!(
            login.fix.unwrap().url.as_deref(),
            Some("https://login.tailscale.com/a/test")
        );
        for (systemd, command) in [
            (
                "yes",
                "sudo systemctl enable --now tailscaled\nsudo tailscale up --operator=\"$USER\"",
            ),
            (
                "no",
                "sudo sh -c 'nohup tailscaled >/var/log/tailscaled.log 2>&1 &'\nsudo tailscale up --operator=\"$USER\"",
            ),
        ] {
            let stopped = fixture(
                "Linux",
                "x86_64",
                &[
                    ("libc", "glibc 2.36"),
                    ("init_systemd", systemd),
                    ("tailscale", "yes"),
                    ("tailscale_status", ""),
                ],
            )
            .prerequisites()
            .unwrap_err();
            assert_eq!(stopped.message, "Tailscale is not running on the server");
            assert_eq!(stopped.fix.unwrap().command.as_deref(), Some(command));
        }
        let stopped_mac = fixture(
            "Darwin",
            "arm64",
            &[("tailscale", "yes"), ("tailscale_status", "")],
        )
        .prerequisites()
        .unwrap_err();
        assert_eq!(
            stopped_mac.fix.unwrap().command.as_deref(),
            Some("open -a Tailscale")
        );
        let no_dns = fixture(
            "Linux",
            "aarch64",
            &[
                ("libc", "glibc 2.40"),
                ("tailscale", "yes"),
                (
                    "tailscale_status",
                    r#"{"BackendState":"Running","Self":{"DNSName":""}}"#,
                ),
            ],
        )
        .prerequisites()
        .unwrap_err();
        assert_eq!(
            no_dns.fix.unwrap().url.as_deref(),
            Some("https://login.tailscale.com/admin/dns")
        );
        assert!(fixture("FreeBSD", "x86_64", &[])
            .prerequisites()
            .unwrap_err()
            .fix
            .is_none());
        assert!(fixture("Linux", "riscv64", &[])
            .prerequisites()
            .unwrap_err()
            .fix
            .is_none());
    }
}
