use super::inspect::Platform;
use serde::Deserialize;
use std::{collections::HashMap, fs, io::ErrorKind, path::Path};

#[derive(Default, Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(super) struct Manifest {
    schema_version: u32,
    repository: String,
    tag: Option<String>,
    pub version: Option<String>,
    assets: HashMap<String, Asset>,
}

#[derive(Debug, Deserialize)]
pub(super) struct Asset {
    pub archive: String,
    pub binary: String,
    pub sha256: String,
    pub url: String,
}

impl Manifest {
    /// `None` when the file does not exist.
    pub fn read(path: &Path) -> Result<Option<Self>, String> {
        match fs::read(path) {
            Ok(contents) => Self::parse(&contents).map(Some),
            Err(err) if err.kind() == ErrorKind::NotFound => Ok(None),
            Err(_) => Err("Could not read the bundled remote helper manifest".into()),
        }
    }

    fn parse(contents: &[u8]) -> Result<Self, String> {
        let manifest: Self = serde_json::from_slice(contents)
            .map_err(|_| "The bundled remote helper manifest is invalid")?;
        if manifest.schema_version != 1 {
            return Err("The bundled remote helper manifest uses an unsupported schema".into());
        }
        if let Some(version) = &manifest.version {
            if semver::Version::parse(version).is_err()
                || manifest.tag.as_deref() != Some(&format!("helper/v{version}"))
            {
                return Err(
                    "The bundled remote helper manifest has an invalid version or tag".into(),
                );
            }
        } else if manifest.tag.is_some() || !manifest.assets.is_empty() {
            return Err("The bundled remote helper manifest is missing its release version".into());
        }
        Ok(manifest)
    }

    fn asset(&self, key: &str) -> Option<&Asset> {
        let asset = self.assets.get(key)?;
        let tag = self.tag.as_deref()?;
        let archive = format!("{key}.tar.gz");
        let url = format!(
            "https://github.com/{}/releases/download/{tag}/{archive}",
            self.repository
        );
        (asset.archive == archive
            && asset.binary == key
            && asset.url == url
            && asset.sha256.len() == 64
            && asset
                .sha256
                .bytes()
                .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
            && self
                .repository
                .split_once('/')
                .is_some_and(|(owner, repo)| {
                    [owner, repo].iter().all(|part| {
                        !part.is_empty()
                            && part
                                .bytes()
                                .all(|b| b.is_ascii_alphanumeric() || b"._-".contains(&b))
                    })
                }))
        .then_some(asset)
    }
}

#[derive(Debug)]
pub(super) enum InstallPlan<'a> {
    AlreadyInstalled(&'a str),
    #[cfg(debug_assertions)]
    BuildFromSource,
    CopySidecars,
    Download {
        helper: &'a Asset,
        cli: &'a Asset,
    },
    MissingAssets,
}

pub(super) fn install_plan<'a>(
    manifest: &'a Manifest,
    platform: Platform,
    arch: &str,
    client_mac_arch: Option<&str>,
    remote_version: Option<&str>,
    has_cli: bool,
) -> InstallPlan<'a> {
    if let Some(version) = manifest.version.as_deref() {
        if has_cli && Some(version) == remote_version {
            return InstallPlan::AlreadyInstalled(version);
        }
    }
    // Local helper builds have no pinned release. Include uncommitted changes
    // even when the server could run the desktop's existing sidecars.
    #[cfg(debug_assertions)]
    if manifest.version.is_none() {
        return InstallPlan::BuildFromSource;
    }
    if platform == Platform::Mac && Some(arch) == client_mac_arch {
        return InstallPlan::CopySidecars;
    }
    let suffix = format!("{}-{arch}", platform.asset_os());
    // Releases before helper/v0.0.435 published Camber-named archives.
    let asset = |name: &str| {
        manifest
            .asset(&format!("amber-{name}-{suffix}"))
            .or_else(|| manifest.asset(&format!("camber-{name}-{suffix}")))
    };
    match (asset("helper"), asset("cli")) {
        (Some(helper), Some(cli)) => InstallPlan::Download { helper, cli },
        _ => InstallPlan::MissingAssets,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn manifest() -> Manifest {
        manifest_with(&[
            "amber-helper-linux-amd64",
            "amber-cli-linux-amd64",
            "amber-helper-darwin-amd64",
        ])
    }

    fn manifest_with(keys: &[&str]) -> Manifest {
        let mut assets = serde_json::Map::new();
        for &key in keys {
            assets.insert(key.into(), json!({
                "archive": format!("{key}.tar.gz"),
                "binary": key,
                "sha256": "0".repeat(64),
                "url": format!("https://github.com/appleton/amber/releases/download/helper/v0.0.434/{key}.tar.gz"),
            }));
        }
        Manifest::parse(
            &serde_json::to_vec(&json!({
                "schemaVersion": 1, "repository": "appleton/amber",
                "tag": "helper/v0.0.434", "version": "0.0.434", "assets": assets,
            }))
            .unwrap(),
        )
        .unwrap()
    }

    #[test]
    fn accepts_contract_and_tolerates_absence() {
        let manifest = manifest();
        assert_eq!(manifest.version.as_deref(), Some("0.0.434"));
        assert!(manifest.asset("amber-helper-linux-amd64").is_some());
        let local = br#"{"schemaVersion":1,"repository":"appleton/amber","tag":null,"version":null,"assets":{}}"#;
        assert!(Manifest::parse(local).unwrap().version.is_none());
        assert!(Manifest::parse(b"{}").is_err());
        let dir = tempfile::tempdir().unwrap();
        assert!(Manifest::read(&dir.path().join("absent"))
            .unwrap()
            .is_none());
    }

    #[test]
    #[cfg(debug_assertions)]
    fn only_unversioned_dev_builds_compile_from_source() {
        let local = Manifest::default();
        for os in [Platform::Linux, Platform::Mac] {
            for arch in ["arm64", "amd64"] {
                assert!(matches!(
                    install_plan(&local, os, arch, Some("arm64"), Some("0.0.434"), true),
                    InstallPlan::BuildFromSource
                ));
            }
        }
    }

    #[test]
    fn chooses_exact_version_then_copy_or_complete_archive_pair() {
        let manifest = manifest();
        let plan =
            |os, arch, version, cli| install_plan(&manifest, os, arch, Some("arm64"), version, cli);
        assert!(matches!(
            plan(Platform::Linux, "amd64", Some("0.0.434"), true),
            InstallPlan::AlreadyInstalled("0.0.434")
        ));
        assert!(matches!(
            plan(Platform::Linux, "amd64", Some("0.0.434"), false),
            InstallPlan::Download { .. }
        ));
        assert!(matches!(
            plan(Platform::Mac, "arm64", None, false),
            InstallPlan::CopySidecars
        ));
        assert!(matches!(
            plan(Platform::Linux, "amd64", Some("0.0.433"), true),
            InstallPlan::Download { .. }
        ));
        assert!(matches!(
            plan(Platform::Mac, "amd64", None, false),
            InstallPlan::MissingAssets
        ));
        assert!(matches!(
            plan(Platform::Linux, "arm64", None, false),
            InstallPlan::MissingAssets
        ));
    }

    #[test]
    fn downloads_camber_named_archives_from_older_releases() {
        let manifest = manifest_with(&["camber-helper-linux-amd64", "camber-cli-linux-amd64"]);
        let InstallPlan::Download { helper, cli } =
            install_plan(&manifest, Platform::Linux, "amd64", None, None, false)
        else {
            panic!("expected a download plan");
        };
        assert_eq!(helper.binary, "camber-helper-linux-amd64");
        assert_eq!(cli.binary, "camber-cli-linux-amd64");
    }
}
