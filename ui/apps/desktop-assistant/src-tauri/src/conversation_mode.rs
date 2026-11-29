//! The desktop process resolves mode once, including across sidecar restarts.
use std::collections::HashMap;
use std::sync::OnceLock;
use std::time::Duration;

use serde_json::Value;
use tokio::sync::oneshot;

pub(super) fn enabled() -> bool {
    static MODE: OnceLock<bool> = OnceLock::new();
    *MODE.get_or_init(|| {
        resolve(
            std::env::var("VITE_CAMBER_SERVER_OWNED").ok().as_deref(),
            option_env!("VITE_CAMBER_SERVER_OWNED"),
        )
    })
}

pub(super) fn resolve(runtime: Option<&str>, compiled: Option<&str>) -> bool {
    match runtime {
        Some("0") => false,
        Some("1") => true,
        _ => compiled == Some("1"),
    }
}

pub(super) fn initialize_options(options: &mut Value, owned: bool) {
    if owned {
        options["serverOwnedConversations"] = Value::Bool(true);
        options["conversationProtocolVersion"] = Value::from(2);
    }
}

pub(super) fn capability(result: &Value) -> Option<&Value> {
    let cap = result.pointer("/capabilities/experimental/conversation")?;
    (cap["protocolVersion"] == 2
        && cap["mode"] == "owned"
        && cap["storeId"].as_str().is_some_and(valid_store_id))
    .then_some(cap)
}

fn valid_store_id(id: &str) -> bool {
    id.len() == 36
        && id.bytes().enumerate().all(|(i, b)| match i {
            8 | 13 | 18 | 23 => b == b'-',
            _ => b.is_ascii_hexdigit(),
        })
}

pub(super) struct Windows<T> {
    by_label: HashMap<String, (String, Option<T>)>,
    pending: HashMap<u64, (String, oneshot::Sender<usize>)>,
}

impl<T> Default for Windows<T> {
    fn default() -> Self {
        Self {
            by_label: HashMap::new(),
            pending: HashMap::new(),
        }
    }
}

impl<T: Clone> Windows<T> {
    pub(super) fn retire_all(&mut self) -> impl Iterator<Item = T> {
        self.pending.clear();
        std::mem::take(&mut self.by_label)
            .into_values()
            .filter_map(|(_, target)| target)
    }

    pub(super) fn replace(&mut self, label: &str, id: String) -> Option<String> {
        let old = self.remove(label);
        self.by_label.insert(label.to_owned(), (id, None));
        old
    }

    pub(super) fn bind(&mut self, label: &str, endpoint: &str, target: T) -> bool {
        let Some((id, slot)) = self.by_label.get_mut(label) else {
            return false;
        };
        if id != endpoint || slot.is_some() {
            return false;
        }
        *slot = Some(target);
        true
    }

    pub(super) fn remove(&mut self, label: &str) -> Option<String> {
        let (old, _) = self.by_label.remove(label)?;
        self.pending.retain(|_, (endpoint, _)| endpoint != &old);
        Some(old)
    }

    pub(super) fn retire(&mut self, endpoint: &str) -> Option<T> {
        let label = self
            .by_label
            .iter()
            .find(|(_, (id, _))| id == endpoint)?
            .0
            .clone();
        let (_, target) = self.by_label.remove(&label)?;
        self.pending.retain(|_, (id, _)| id != endpoint);
        target
    }

    pub(super) fn matches(&self, label: &str, endpoint: &str) -> bool {
        self.by_label
            .get(label)
            .is_some_and(|(id, _)| id == endpoint)
    }

    pub(super) fn begin(
        &mut self,
        endpoint: &str,
        batch: u64,
    ) -> Option<(T, oneshot::Receiver<usize>)> {
        let (_, target) = self.by_label.values().find(|(id, _)| id == endpoint)?;
        if self
            .pending
            .values()
            .filter(|(id, _)| id == endpoint)
            .count()
            >= super::HELPER_NOTIFICATION_QUEUE_CAPACITY
        {
            return None;
        }
        let target = target.as_ref()?.clone();
        let (tx, rx) = oneshot::channel();
        self.pending.insert(batch, (endpoint.to_owned(), tx));
        Some((target, rx))
    }

    pub(super) fn ack(&mut self, label: &str, endpoint: &str, batch: u64, applied: usize) {
        if self.matches(label, endpoint)
            && self
                .pending
                .get(&batch)
                .is_some_and(|(id, _)| id == endpoint)
        {
            if let Some((_, tx)) = self.pending.remove(&batch) {
                let _ = tx.send(applied);
            }
        }
    }

    pub(super) fn finish(&mut self, batch: u64) {
        self.pending.remove(&batch);
    }
}

// Each private batch contains exactly one delivery. A zero-length prefix,
// reload, or missing acknowledgement requires replay from the applied cursor.
pub(super) async fn applied(rx: oneshot::Receiver<usize>, deadline: Duration) -> bool {
    matches!(tokio::time::timeout(deadline, rx).await, Ok(Ok(1)))
}
