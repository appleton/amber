use std::{path::Path, process::Stdio, time::Duration};
use tempfile::TempDir;
use tokio::{
    io::{self, AsyncRead, AsyncReadExt, AsyncWriteExt},
    process::Command,
    time::timeout,
};

const OUTPUT_LIMIT: usize = 512 * 1024;
pub(super) const SSH: &str = "/usr/bin/ssh";
// SSH sessions can start with a minimal PATH. Include the common user tool
// locations the helper's provider launcher also checks.
const REMOTE_PATH: &str = r#"export PATH="$HOME/.local/bin:$PATH:$HOME/bin:/opt/homebrew/bin:/usr/local/bin:$HOME/.volta/bin:$HOME/.asdf/shims:$HOME/.local/share/mise/shims:$HOME/.npm-global/bin:$HOME/.bun/bin:$HOME/.cargo/bin""#;

pub(in crate::remote) fn validate_target(target: &str) -> Result<(), String> {
    let valid_part = |part: &str| {
        !part.is_empty()
            && !part.starts_with('-')
            && part
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"._-+:[]%".contains(&b))
    };
    let valid = target.len() <= 255
        && match target.split_once('@') {
            Some((user, host)) => valid_part(user) && valid_part(host),
            None => valid_part(target),
        };
    valid
        .then_some(())
        .ok_or_else(|| "Enter a valid SSH host alias or user@host".into())
}

pub(in crate::remote) fn forward(target: &str, local_port: u16, remote_port: u16) -> Command {
    let mut ssh = Command::new(SSH);
    ssh.env("SSH_ASKPASS_REQUIRE", "never").args([
        "-NT",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=10",
        "-o",
        "StrictHostKeyChecking=yes",
        "-o",
        "ExitOnForwardFailure=yes",
        "-o",
        "ServerAliveInterval=15",
        "-o",
        "ControlPath=none",
        "-o",
        "ForkAfterAuthentication=no",
        "-o",
        "RemoteCommand=none",
        "-o",
        "PermitLocalCommand=no",
        "-o",
        "ClearAllForwardings=no",
        "-L",
        &format!("127.0.0.1:{local_port}:127.0.0.1:{remote_port}"),
        "--",
        target,
    ]);
    ssh
}

pub(super) fn shell_quote(value: &str) -> String {
    format!("'{}'", value.replace('\'', "'\\''"))
}

// Only the saved setup alias reaches ssh. No credentials or checkout
// details are interpolated into the remote command.
pub(in crate::remote) fn git_proxy(target: &str) -> Result<Command, String> {
    validate_target(target)?;
    let script = shell_quote(include_str!("git-proxy.sh"));
    let mut command = Ssh::base_command();
    command.args([
        "-o",
        "ControlPath=none",
        "-o",
        "ForkAfterAuthentication=no",
        "--",
        target,
        &format!("exec sh -c {script}"),
    ]);
    Ok(command)
}

pub(super) struct Ssh {
    target: String,
    control_dir: TempDir,
}

impl Ssh {
    pub fn new(target: String) -> Result<Self, String> {
        // Keep the socket path short enough for macOS Unix-domain sockets.
        let control_dir = tempfile::Builder::new()
            .prefix("camber-ssh-")
            .tempdir_in("/tmp")
            .map_err(|_| "Could not create a private SSH control directory")?;
        Ok(Self {
            target,
            control_dir,
        })
    }

    pub fn target(&self) -> &str {
        &self.target
    }

    fn base_command() -> Command {
        let mut ssh = Command::new(SSH);
        ssh.env("SSH_ASKPASS_REQUIRE", "never");
        ssh.args([
            "-o",
            "BatchMode=yes",
            "-o",
            "ConnectTimeout=10",
            "-o",
            "StrictHostKeyChecking=yes",
            "-o",
            "ClearAllForwardings=yes",
            "-o",
            "RemoteCommand=none",
            "-o",
            "PermitLocalCommand=no",
            "-T",
        ]);
        ssh
    }

    fn command(&self) -> Command {
        let mut ssh = Self::base_command();
        ssh.args(["-o", "ControlMaster=auto", "-o", "ControlPersist=60", "-o"])
            .arg(format!(
                "ControlPath={}/%C",
                self.control_dir.path().display()
            ));
        ssh
    }

    pub async fn connect(&self) -> Result<Output, String> {
        let mut ssh = self.command();
        ssh.args(["--", self.target(), "true"]);
        run(ssh, io::empty(), Duration::from_secs(15)).await
    }

    pub async fn script(
        &self,
        script: &str,
        args: &[&str],
        seconds: u64,
    ) -> Result<Output, String> {
        let script = format!("{REMOTE_PATH}\n{script}");
        self.remote("sh -s --", args, script.as_bytes(), seconds)
            .await
    }

    pub async fn upload(&self, script: &str, args: &[&str], file: &Path) -> Result<Output, String> {
        let file = tokio::fs::File::open(file)
            .await
            .map_err(|_| "Could not read the local Amber binary")?;
        let command = format!(
            "sh -c {} sh",
            shell_quote(&format!("{REMOTE_PATH}\n{script}"))
        );
        self.remote(&command, args, file, 120).await
    }

    async fn remote(
        &self,
        command: &str,
        args: &[&str],
        input: impl AsyncRead + Unpin,
        seconds: u64,
    ) -> Result<Output, String> {
        let mut remote = command.to_owned();
        for arg in args {
            remote.push(' ');
            remote.push_str(&shell_quote(arg));
        }
        let mut ssh = self.command();
        ssh.args(["--", self.target(), &remote]);
        run(ssh, input, Duration::from_secs(seconds)).await
    }

    pub async fn close(&self) {
        let mut ssh = self.command();
        ssh.args(["-O", "exit", "--", self.target()]);
        let _ = run(ssh, io::empty(), Duration::from_secs(2)).await;
    }
}

// A fix can outlive the original setup connection. Use a standalone session
// so cancelling it drops the SSH process without leaving a control master.
pub(super) fn fix_command(target: &str, command: &str) -> Command {
    let mut ssh = Ssh::base_command();
    let script = format!("exec 2>&1\n{REMOTE_PATH}\n{command}");
    ssh.args([
        "-o",
        "ControlPath=none",
        "-o",
        "ControlMaster=no",
        "--",
        target,
    ])
    .arg(format!("sh -ec {}", shell_quote(&script)));
    ssh
}

pub(super) async fn stream(
    mut command: Command,
    emit: impl Fn(String) + Sync,
) -> Result<(), String> {
    let mut child = command
        .kill_on_drop(true)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| "Could not start the setup command")?;
    let stdout = child.stdout.take().expect("piped stdout");
    let stderr = child.stderr.take().expect("piped stderr");
    let (status, (), ()) = timeout(Duration::from_secs(600), async {
        tokio::try_join!(
            child.wait(),
            stream_output(stdout, &emit),
            stream_output(stderr, &emit),
        )
    })
    .await
    .map_err(|_| "Setup command timed out")?
    .map_err(|_| "Could not read setup command output")?;
    if !status.success() {
        return Err(format!("Command failed ({status})"));
    }
    Ok(())
}

async fn stream_output(
    mut reader: impl AsyncRead + Unpin,
    emit: &impl Fn(String),
) -> io::Result<()> {
    let mut buffer = [0; 4096];
    let mut pending = 0;
    loop {
        let count = reader.read(&mut buffer[pending..]).await?;
        let bytes = &buffer[..pending + count];
        // Keep an incomplete UTF-8 character for the next read. Do not wait
        // for a newline, as a login prompt can be the last thing printed.
        let end = match std::str::from_utf8(bytes) {
            Err(err) if count != 0 && err.error_len().is_none() => err.valid_up_to(),
            _ => bytes.len(),
        };
        if end > 0 {
            emit(String::from_utf8_lossy(&bytes[..end]).into_owned());
        }
        if count == 0 {
            return Ok(());
        }
        pending = bytes.len() - end;
        buffer.copy_within(end..end + pending, 0);
    }
}

pub(super) struct Output {
    pub success: bool,
    pub stdout: String,
    pub stderr: String,
    pub truncated: bool,
}

impl Output {
    pub fn detail(&self) -> String {
        [self.stdout.trim(), self.stderr.trim()]
            .into_iter()
            .filter(|value| !value.is_empty())
            .collect::<Vec<_>>()
            .join("\n")
    }
}

pub(super) async fn run(
    mut command: Command,
    mut input: impl AsyncRead + Unpin,
    limit: Duration,
) -> Result<Output, String> {
    let mut child = command
        .kill_on_drop(true)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| "Could not start the setup process")?;
    let mut stdin = child.stdin.take().expect("piped stdin");
    let stdout = child.stdout.take().expect("piped stdout");
    let stderr = child.stderr.take().expect("piped stderr");
    let (status, (stdout, stdout_truncated), (stderr, stderr_truncated), ()) =
        timeout(limit, async {
            tokio::try_join!(
                child.wait(),
                read_output(stdout),
                read_output(stderr),
                async move {
                    // SSH may close stdin on failure before reading the script.
                    let write = io::copy(&mut input, &mut stdin).await;
                    if let Err(err) = write {
                        if err.kind() != io::ErrorKind::BrokenPipe {
                            return Err(err);
                        }
                    }
                    stdin.shutdown().await.or_else(|err| {
                        if err.kind() == io::ErrorKind::BrokenPipe {
                            Ok(())
                        } else {
                            Err(err)
                        }
                    })
                }
            )
        })
        .await
        .map_err(|_| "Setup command timed out")?
        .map_err(|_| "Could not read or write setup command output")?;
    Ok(Output {
        success: status.success(),
        stdout,
        stderr,
        truncated: stdout_truncated || stderr_truncated,
    })
}

pub(in crate::remote) async fn read_output(
    mut reader: impl AsyncRead + Unpin,
) -> io::Result<(String, bool)> {
    let mut captured = Vec::new();
    let mut buffer = [0; 8192];
    let mut truncated = false;
    loop {
        let count = reader.read(&mut buffer).await?;
        if count == 0 {
            return Ok((String::from_utf8_lossy(&captured).into_owned(), truncated));
        }
        let keep = count.min(OUTPUT_LIMIT - captured.len());
        captured.extend_from_slice(&buffer[..keep]);
        truncated |= keep < count;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_ssh_destinations() {
        for ok in [
            "build-mac",
            "a.user@work.example",
            "ubuntu@192.0.2.2",
            "me@::1",
            "fe80::1%en0",
        ] {
            assert!(validate_target(ok).is_ok(), "{ok}");
        }
        for bad in [
            "",
            "-oProxyCommand=foo",
            "user@-host",
            "user@@host",
            "user@",
            "@host",
            "host other",
            "host\n",
            "host\0",
            "host;true",
            "host\u{2003}",
            "ssh://user@host",
        ] {
            assert!(validate_target(bad).is_err(), "{bad:?}");
        }
        assert!(validate_target(&"x".repeat(256)).is_err());
    }

    #[test]
    fn quotes_empty_and_arbitrary_arguments() {
        let value = "a'b \"$HOME\"; `date`\nline";
        assert_eq!(shell_quote(""), "''");
        assert_eq!(shell_quote("a'b"), "'a'\\''b'");
        let output = std::process::Command::new("sh")
            .args(["-c", &format!("printf '%s' {}", shell_quote(value))])
            .output()
            .unwrap();
        assert_eq!(output.stdout, value.as_bytes());
    }

    #[tokio::test]
    async fn streams_before_exit_and_reports_stderr_and_failure() {
        let (send, mut receive) = tokio::sync::mpsc::unbounded_channel();
        let dir = tempfile::tempdir().unwrap();
        let mut command = Command::new("sh");
        command.current_dir(dir.path()).args([
            "-c",
            "printf 'login'; while ! test -e ready; do sleep 0.02; done; echo failed >&2; exit 7",
        ]);
        let task = tokio::spawn(stream(command, move |text| send.send(text).unwrap()));
        let first = timeout(Duration::from_secs(5), receive.recv())
            .await
            .unwrap();
        assert_eq!(first.as_deref(), Some("login"));
        assert!(!task.is_finished());
        std::fs::write(dir.path().join("ready"), "").unwrap();
        assert!(task.await.unwrap().unwrap_err().contains('7'));
        assert_eq!(receive.recv().await.as_deref(), Some("failed\n"));
    }

    #[test]
    fn fix_uses_a_standalone_ssh_session_and_quotes_multiline_commands() {
        let command = fix_command("build", "echo 'hello'\necho \"$USER\"");
        let args: Vec<_> = command
            .as_std()
            .get_args()
            .map(|a| a.to_str().unwrap())
            .collect();
        assert!(args.contains(&"StrictHostKeyChecking=yes"));
        assert!(args.contains(&"ControlPath=none"));
        assert_eq!(&args[args.len() - 3..args.len() - 1], ["--", "build"]);
        let output = std::process::Command::new("sh")
            .env("USER", "tester")
            .args(["-c", args.last().unwrap()])
            .output()
            .unwrap();
        assert_eq!(output.stdout, b"hello\ntester\n");
    }

    #[tokio::test]
    async fn bounds_both_captured_streams() {
        let mut command = Command::new("sh");
        command.args([
            "-c",
            "head -c 600000 /dev/zero; head -c 600000 /dev/zero >&2",
        ]);
        let output = run(command, io::empty(), Duration::from_secs(5))
            .await
            .unwrap();
        assert!(output.success && output.truncated);
        assert_eq!(output.stdout.len(), OUTPUT_LIMIT);
        assert_eq!(output.stderr.len(), OUTPUT_LIMIT);
    }
}
