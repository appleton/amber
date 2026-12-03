//! Owned protocol negotiation and per-window stream delivery.
use std::collections::{HashMap, HashSet};
use std::time::Duration;

use serde_json::Value;
use tokio::sync::oneshot;

pub(super) const PROTOCOL_VERSION: u8 = 2;

pub(super) fn capability(result: &Value) -> Option<&Value> {
    let cap = result.pointer("/capabilities/experimental/conversation")?;
    (cap["protocolVersion"] == PROTOCOL_VERSION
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
    watched: HashSet<String>,
    pending: HashMap<u64, Pending>,
}

struct Pending {
    endpoint: String,
    request: Value,
    subscription: Option<String>,
    control: bool,
    reads: Option<super::BatchReads>,
    ack: oneshot::Sender<usize>,
}

impl<T> Default for Windows<T> {
    fn default() -> Self {
        Self {
            by_label: HashMap::new(),
            watched: HashSet::new(),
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

    pub(super) fn watch(&mut self, label: &str) -> bool {
        self.watched.insert(label.to_owned())
    }

    pub(super) fn destroy(&mut self, label: &str) -> Option<String> {
        self.watched.remove(label);
        self.remove(label)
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
        self.pending.retain(|_, p| p.endpoint != old);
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
        self.pending.retain(|_, p| p.endpoint != endpoint);
        target
    }

    pub(super) fn matches(&self, label: &str, endpoint: &str) -> bool {
        self.by_label
            .get(label)
            .is_some_and(|(id, _)| id == endpoint)
    }

    #[cfg(test)]
    pub(super) fn begin(
        &mut self,
        endpoint: &str,
        batch: u64,
    ) -> Option<(T, oneshot::Receiver<usize>)> {
        self.begin_delivery(endpoint, batch, Value::Null, None, false, None)
    }

    pub(super) fn begin_delivery(
        &mut self,
        endpoint: &str,
        batch: u64,
        request: Value,
        subscription: Option<String>,
        control: bool,
        reads: Option<super::BatchReads>,
    ) -> Option<(T, oneshot::Receiver<usize>)> {
        let (_, target) = self.by_label.values().find(|(id, _)| id == endpoint)?;
        // Scoped resets need independent, bounded capacity under data backpressure.
        if self
            .pending
            .values()
            .filter(|p| p.endpoint == endpoint && p.control == control)
            .count()
            >= super::HELPER_NOTIFICATION_QUEUE_CAPACITY
        {
            return None;
        }
        let target = target.as_ref()?.clone();
        let (ack, rx) = oneshot::channel();
        self.pending.insert(
            batch,
            Pending {
                endpoint: endpoint.to_owned(),
                request,
                subscription,
                control,
                reads,
                ack,
            },
        );
        Some((target, rx))
    }

    pub(super) fn cancel_request(&mut self, id: &Value) {
        self.pending.retain(|_, p| &p.request != id);
    }

    pub(super) fn stop(&mut self, endpoint: &str, subscription: &str) {
        self.pending.retain(|_, p| {
            p.endpoint != endpoint || p.subscription.as_deref() != Some(subscription)
        });
    }

    pub(super) fn start_read(&mut self, endpoint: &str, params: &Value) -> Vec<u64> {
        self.pending
            .iter_mut()
            .filter_map(|(id, p)| {
                (p.endpoint == endpoint
                    && params.get("subscriptionId").is_none_or(|s| {
                        s.as_str()
                            .is_some_and(|s| Some(s) == p.subscription.as_deref())
                    })
                    && p.reads.as_mut().is_some_and(|reads| reads.start(params)))
                .then_some(*id)
            })
            .collect()
    }

    pub(super) fn finish_read(&mut self, ids: Vec<u64>) {
        for id in ids {
            if let Some(reads) = self.pending.get_mut(&id).and_then(|p| p.reads.as_mut()) {
                reads.finish();
            }
        }
    }

    pub(super) fn ack(&mut self, label: &str, endpoint: &str, batch: u64, applied: usize) {
        if self.matches(label, endpoint)
            && self
                .pending
                .get(&batch)
                .is_some_and(|p| p.endpoint == endpoint)
        {
            if let Some(p) = self.pending.remove(&batch) {
                let _ = p.ack.send(applied);
            }
        }
    }

    pub(super) fn finish(&mut self, batch: u64) {
        self.pending.remove(&batch);
    }
}

// Each private batch contains exactly one delivery. A zero-length prefix,
// reload, or missing acknowledgement requires replay from the applied cursor.
pub(super) async fn applied(rx: oneshot::Receiver<usize>, deadline: Duration) -> Option<usize> {
    tokio::time::timeout(deadline, rx).await.ok()?.ok()
}
