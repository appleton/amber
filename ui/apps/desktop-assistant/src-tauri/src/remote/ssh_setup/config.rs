use super::ssh::validate_target;
use std::{
    collections::{BTreeSet, HashSet},
    fs,
    io::{self, ErrorKind},
    path::{Path, PathBuf},
};

pub(super) fn aliases(home: &Path) -> Vec<String> {
    let ssh_dir = home.join(".ssh");
    let mut hosts = BTreeSet::new();
    if read_config(
        &ssh_dir.join("config"),
        home,
        &mut hosts,
        &mut HashSet::new(),
        0,
    )
    .is_err()
    {
        return Vec::new();
    }
    hosts.into_iter().collect()
}

fn read_config(
    path: &Path,
    home: &Path,
    hosts: &mut BTreeSet<String>,
    seen: &mut HashSet<PathBuf>,
    depth: usize,
) -> io::Result<()> {
    if depth >= 16 {
        return Err(io::Error::other("Too many SSH config includes"));
    }
    if !seen.insert(path.canonicalize()?) {
        return Ok(());
    }
    for line in fs::read_to_string(path)?.lines() {
        let trimmed = line.trim_start();
        let (keyword, args) = trimmed.split_at(
            trimmed
                .find(|ch: char| ch.is_whitespace() || ch == '=')
                .unwrap_or(trimmed.len()),
        );
        if !keyword.eq_ignore_ascii_case("host") && !keyword.eq_ignore_ascii_case("include") {
            continue;
        }
        let args = args.trim_start().strip_prefix('=').unwrap_or(args);
        let words = arguments(args)?;
        if words.is_empty() {
            return Err(invalid_config());
        }
        for word in words {
            if keyword.eq_ignore_ascii_case("host") {
                if !word.contains(['*', '?', '!', '@']) && validate_target(&word).is_ok() {
                    hosts.insert(word);
                }
            } else {
                let Some(pattern) = include_pattern(&word, home)? else {
                    continue;
                };
                for included in expand(&pattern)? {
                    read_config(&included, home, hosts, seen, depth + 1)?;
                }
            }
        }
    }
    Ok(())
}

fn include_pattern(word: &str, home: &Path) -> io::Result<Option<PathBuf>> {
    let mut expanded = String::new();
    let mut rest = word;
    while let Some(index) = rest.find(['%', '$']) {
        expanded.push_str(&rest[..index]);
        rest = &rest[index..];
        if let Some(variable) = rest.strip_prefix("${") {
            let (name, remaining) = variable.split_once('}').ok_or_else(invalid_config)?;
            expanded.push_str(&std::env::var(name).map_err(|_| invalid_config())?);
            rest = remaining;
        } else if let Some(remaining) = rest.strip_prefix("%%") {
            expanded.push('%');
            rest = remaining;
        } else if let Some(remaining) = rest.strip_prefix("%d") {
            expanded.push_str(home.to_str().ok_or_else(invalid_config)?);
            rest = remaining;
        } else if let Some(remaining) = rest.strip_prefix("%u") {
            expanded.push_str(&std::env::var("USER").map_err(|_| invalid_config())?);
            rest = remaining;
        } else if rest.starts_with('%') {
            // OpenSSH resolves destination-dependent tokens when connecting.
            return Ok(None);
        } else {
            expanded.push('$');
            rest = &rest[1..];
        }
    }
    expanded.push_str(rest);
    let pattern = match expanded.strip_prefix("~/") {
        Some(relative) => home.join(relative),
        None => home.join(".ssh").join(expanded),
    };
    Ok(Some(pattern))
}

// ssh_config uses glob(3) for Include and resolves relative paths from ~/.ssh.
#[cfg(unix)]
fn expand(pattern: &Path) -> io::Result<Vec<PathBuf>> {
    use std::{
        ffi::{CStr, CString, OsStr},
        os::unix::ffi::OsStrExt,
    };
    let pattern = CString::new(pattern.as_os_str().as_bytes())
        .map_err(|_| io::Error::new(ErrorKind::InvalidData, "Invalid SSH include"))?;
    let mut result = unsafe { std::mem::zeroed::<libc::glob_t>() };
    // glob initializes the result and any allocated paths belong to it until globfree.
    let status = unsafe { libc::glob(pattern.as_ptr(), libc::GLOB_ERR, None, &mut result) };
    let paths = match status {
        0 => (0..result.gl_pathc)
            .map(|index| unsafe {
                let path = CStr::from_ptr(*result.gl_pathv.add(index));
                PathBuf::from(OsStr::from_bytes(path.to_bytes()))
            })
            .collect(),
        libc::GLOB_NOMATCH => Vec::new(),
        _ => {
            unsafe { libc::globfree(&mut result) };
            return Err(io::Error::other("Could not expand SSH include"));
        }
    };
    unsafe { libc::globfree(&mut result) };
    Ok(paths)
}

#[cfg(not(unix))]
fn expand(_: &Path) -> io::Result<Vec<PathBuf>> {
    Ok(Vec::new())
}

fn arguments(line: &str) -> io::Result<Vec<String>> {
    let mut words = Vec::new();
    let mut word = String::new();
    let mut quote = None;
    let mut chars = line.chars();
    while let Some(ch) = chars.next() {
        match ch {
            '\\' => word.push(chars.next().ok_or_else(invalid_config)?),
            ch if quote == Some(ch) => quote = None,
            ch if quote.is_some() => word.push(ch),
            '"' | '\'' => quote = Some(ch),
            '#' if word.is_empty() => break,
            ch if ch.is_whitespace() => {
                if !word.is_empty() {
                    words.push(std::mem::take(&mut word));
                }
            }
            ch => word.push(ch),
        }
    }
    if quote.is_some() {
        return Err(invalid_config());
    }
    if !word.is_empty() {
        words.push(word);
    }
    Ok(words)
}

fn invalid_config() -> io::Error {
    io::Error::new(ErrorKind::InvalidData, "Invalid SSH config")
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    #[test]
    fn follows_includes_and_returns_sorted_unique_literal_aliases() {
        let home = tempfile::tempdir().unwrap();
        let ssh = home.path().join(".ssh");
        fs::create_dir_all(ssh.join("config parts")).unwrap();
        fs::write(ssh.join("config"), "hOsT zeta alpha !blocked *-prod q?\nInclude=\"config parts/[ab]*.conf\" missing/*.conf\nHost = last # ignored\n").unwrap();
        fs::write(
            ssh.join("config parts/a.conf"),
            "Host beta \"alpha\"\nInclude ~/.ssh/config\nInclude %d/.ssh/nested.conf %h/not-known.conf",
        )
        .unwrap();
        fs::write(ssh.join("config parts/b.conf"), "Host aardvark").unwrap();
        fs::write(ssh.join("config parts/c.conf"), "Host excluded").unwrap();
        fs::write(ssh.join("nested.conf"), "Host nested").unwrap();
        assert_eq!(
            aliases(home.path()),
            ["aardvark", "alpha", "beta", "last", "nested", "zeta"]
        );
    }

    #[test]
    fn missing_and_invalid_configs_return_empty() {
        let home = tempfile::tempdir().unwrap();
        assert!(aliases(home.path()).is_empty());
        fs::create_dir(home.path().join(".ssh")).unwrap();
        fs::write(
            home.path().join(".ssh/config"),
            "Host good\nInclude \"unterminated",
        )
        .unwrap();
        assert!(aliases(home.path()).is_empty());
    }
}
