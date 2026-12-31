//! Development builds only. Build from the desktop's own checkout, never a
//! workspace or build command supplied by the remote host.
use super::{inspect::Platform, ssh, StepResult};
use std::{path::Path, time::Duration};
use tempfile::TempDir;
use tokio::{io, process::Command};

pub(super) async fn build(platform: Platform, arch: &str) -> Result<TempDir, StepResult> {
    let root = Path::new(env!("CARGO_MANIFEST_DIR"))
        .ancestors()
        .nth(4)
        .filter(|dir| dir.join("cmd/amber-helper/main.go").is_file())
        .ok_or_else(|| {
            StepResult::failed("Could not find this development build’s Amber checkout")
        })?;
    let out = tempfile::tempdir()
        .map_err(|e| StepResult::failed(format!("Could not create a build directory: {e}")))?;
    let mut command = build_command(platform, arch, out.path())?;
    let tool = command
        .as_std()
        .get_program()
        .to_string_lossy()
        .into_owned();
    command.current_dir(root);
    let output = ssh::run(command, io::empty(), Duration::from_secs(900))
        .await
        .map_err(|cause| {
            StepResult::failed(format!("Could not build Amber using {tool}. {cause}"))
        })?;
    if !output.success {
        return Err(StepResult::failed(format!(
            "Could not build the Amber helper and CLI for {}-{arch} using {tool}",
            platform.asset_os()
        ))
        .with_detail(output.detail()));
    }
    Ok(out)
}

fn build_command(platform: Platform, arch: &str, out: &Path) -> Result<Command, StepResult> {
    let cpu = match arch {
        "amd64" => "x86_64",
        "arm64" => "aarch64",
        _ => return Err(StepResult::failed("Unsupported server architecture")),
    };
    let mut cmd =
        Command::new(crate::identity::var_os("AMBER_GO_BINARY").unwrap_or_else(|| "go".into()));
    cmd.env("GOOS", platform.asset_os())
        .env("GOARCH", arch)
        .env("CGO_ENABLED", "1")
        .args([
            "build",
            "-mod=readonly",
            "-buildvcs=false",
            "-tags=fts5",
            "-trimpath",
        ]);
    match platform {
        Platform::Linux => {
            // SQLite needs cgo. Link musl statically so the host needs no loader.
            cmd.env("CC", format!("zig cc -target {cpu}-linux-musl"))
                .arg("-ldflags=-s -w -linkmode=external -extldflags=-static");
        }
        Platform::Mac => {
            cmd.env("CC", "clang")
                .env("MACOSX_DEPLOYMENT_TARGET", "14.4")
                .arg("-ldflags=-s -w");
        }
    }
    cmd.arg("-o")
        .arg(out)
        .args(["./cmd/amber-helper", "./cmd/amber"]);
    Ok(cmd)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rejects_unknown_architectures_before_starting_a_build() {
        assert!(build_command(Platform::Linux, "x86_64 --config=ci", Path::new("/tmp")).is_err());
    }

    #[cfg(target_os = "macos")]
    #[tokio::test]
    #[ignore = "runs the real Go, Zig and Clang toolchains for all four targets"]
    async fn builds_both_binaries_for_each_supported_host() {
        for (platform, arch, expected) in [
            (
                Platform::Linux,
                "amd64",
                "ELF 64-bit LSB executable, x86-64",
            ),
            (
                Platform::Linux,
                "arm64",
                "ELF 64-bit LSB executable, ARM aarch64",
            ),
            (Platform::Mac, "amd64", "Mach-O 64-bit executable x86_64"),
            (Platform::Mac, "arm64", "Mach-O 64-bit executable arm64"),
        ] {
            let built = build(platform, arch).await.unwrap();
            for name in ["amber-helper", "amber"] {
                let info = std::process::Command::new("/usr/bin/file")
                    .arg("-b")
                    .arg(built.path().join(name))
                    .output()
                    .unwrap();
                let description = String::from_utf8(info.stdout).unwrap();
                assert!(description.starts_with(expected), "{name}: {description}");
                if platform == Platform::Linux {
                    assert!(
                        description.contains("statically linked"),
                        "{name}: {description}"
                    );
                }
            }
        }
    }
}
