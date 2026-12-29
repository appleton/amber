use serde_json::Value;
use std::ffi::OsString;

pub fn method(name: &str) -> String {
    name.strip_prefix("camber/")
        .map(|suffix| format!("amber/{suffix}"))
        .unwrap_or_else(|| name.to_owned())
}

pub fn legacy_method(name: &str) -> String {
    name.strip_prefix("amber/")
        .map(|suffix| format!("camber/{suffix}"))
        .unwrap_or_else(|| name.to_owned())
}

pub fn var_os(key: &str) -> Option<OsString> {
    std::env::var_os(key).or_else(|| {
        if key.starts_with("AMBER_") || key.starts_with("AMBERQA_") {
            std::env::var_os(format!("CAMBER{}", &key[5..]))
        } else {
            None
        }
    })
}

pub fn var(key: &str) -> Result<String, std::env::VarError> {
    var_os(key)
        .ok_or(std::env::VarError::NotPresent)?
        .into_string()
        .map_err(std::env::VarError::NotUnicode)
}

pub fn environment(values: Vec<(String, String)>) -> Vec<(String, String)> {
    let mut result = Vec::with_capacity(values.len() * 2);
    for (key, value) in values {
        if key.starts_with("AMBER_") || key.starts_with("AMBERQA_") {
            result.push((format!("CAMBER{}", &key[5..]), value.clone()));
        }
        result.push((key, value));
    }
    result
}

// Translate reserved metadata keys and RPC method fields, never user text.
pub fn protocol(value: &mut Value, legacy: bool) {
    let translate = if legacy { legacy_method } else { method };
    match value {
        Value::Array(items) => {
            for item in items {
                protocol(item, legacy);
            }
        }
        Value::Object(fields) => {
            let named = fields.contains_key("name");
            let keys: Vec<_> = fields.keys().cloned().collect();
            for key in keys {
                if key == "rawInput" || key == "rawOutput" {
                    continue;
                }
                if let Some(item) = fields.get_mut(&key) {
                    protocol(item, legacy);
                    if key == "method" {
                        if let Some(name) = item.as_str() {
                            *item = Value::String(translate(name));
                        }
                    }
                }
                if key == "methodId" || (key == "id" && named) {
                    if let Some(name) = fields.get(&key).and_then(Value::as_str) {
                        let (from, to) = if legacy {
                            ("amber-", "camber-")
                        } else {
                            ("camber-", "amber-")
                        };
                        for suffix in ["claude-account", "codex-account", "codex-device"] {
                            if name == format!("{from}{suffix}") {
                                fields.insert(key.clone(), Value::String(format!("{to}{suffix}")));
                                break;
                            }
                        }
                    }
                }
                let next = translate(&key);
                if next != key {
                    if let Some(item) = fields.remove(&key) {
                        if legacy {
                            fields.insert(next, item);
                        } else {
                            fields.entry(next).or_insert(item);
                        }
                    }
                }
            }
        }
        _ => {}
    }
}
