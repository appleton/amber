use super::ssh_setup::{ssh, steps::forward_failure};
use std::{
    collections::HashMap,
    net::{Ipv4Addr, SocketAddr, TcpListener},
    process::Stdio,
    sync::{Arc, Mutex, Weak},
    time::Duration,
};
use tokio::{
    net::TcpStream,
    process::{Child, Command},
    sync::watch,
    task::JoinHandle,
    time::{self, Instant},
};
use uuid::Uuid;

pub(super) const LOOPBACK_PORT: u16 = 18737;
pub(super) const LOOPBACK_ORIGIN: &str = "https://127.0.0.1:18737";

#[derive(Default)]
pub(super) struct Tunnels(Mutex<Registry>);

#[derive(Default)]
struct Registry {
    active: HashMap<Uuid, Weak<Tunnel>>,
    closed: bool,
}

impl Tunnels {
    pub fn acquire(&self, id: Uuid, target: &str) -> Result<Arc<Tunnel>, String> {
        ssh::validate_target(target)?;
        self.get_or_start(id, || {
            Tunnel::start(target.to_owned(), |target, port| {
                ssh::forward(target, port, LOOPBACK_PORT)
            })
        })
    }

    fn get_or_start(
        &self,
        id: Uuid,
        start: impl FnOnce() -> Tunnel,
    ) -> Result<Arc<Tunnel>, String> {
        let mut registry = self.0.lock().unwrap();
        if registry.closed {
            return Err("Amber is shutting down".into());
        }
        registry
            .active
            .retain(|_, tunnel| tunnel.strong_count() > 0);
        if let Some(tunnel) = registry.active.get(&id).and_then(Weak::upgrade) {
            return Ok(tunnel);
        }
        let tunnel = Arc::new(start());
        registry.active.insert(id, Arc::downgrade(&tunnel));
        Ok(tunnel)
    }

    pub fn shutdown(&self) {
        let mut registry = self.0.lock().unwrap();
        registry.closed = true;
        for tunnel in registry
            .active
            .drain()
            .filter_map(|(_, tunnel)| tunnel.upgrade())
        {
            tunnel.stop();
        }
    }
}

// Sessions and setup steps hold leases. Clients only observe the route, so a
// pending request cannot keep the SSH process alive after its session closes.
pub(super) struct Tunnel {
    route: Route,
    process: Arc<Mutex<Process>>,
    worker: JoinHandle<()>,
}

impl Tunnel {
    fn start(target: String, forward: fn(&str, u16) -> Command) -> Self {
        let (status, route) = watch::channel(Status::Starting);
        let process = Arc::new(Mutex::new(Process::default()));
        let worker = tokio::spawn(supervise(target, process.clone(), status, forward));
        Self {
            route: Route(route),
            process,
            worker,
        }
    }

    pub fn route(&self) -> Route {
        self.route.clone()
    }

    fn stop(&self) {
        let mut process = self.process.lock().unwrap();
        process.stopped = true;
        // Kill synchronously through the child's kill-on-drop, including
        // when the application is about to exit the runtime.
        process.child = None;
        self.worker.abort();
    }
}

impl Drop for Tunnel {
    fn drop(&mut self) {
        self.stop();
    }
}

#[derive(Clone)]
pub(super) struct Route(watch::Receiver<Status>);

impl Route {
    pub async fn address(&self) -> Result<SocketAddr, String> {
        let mut status = self.0.clone();
        loop {
            let closed = || "SSH tunnel closed".to_owned();
            status.has_changed().map_err(|_| closed())?;
            match &*status.borrow_and_update() {
                Status::Starting => {}
                Status::Ready(address) => return Ok(*address),
                Status::Failed(error) => return Err(error.clone()),
            }
            status.changed().await.map_err(|_| closed())?;
        }
    }

    #[cfg(test)]
    pub fn ready(address: SocketAddr) -> (Self, impl Drop) {
        let (sender, receiver) = watch::channel(Status::Ready(address));
        (Self(receiver), sender)
    }
}

enum Status {
    Starting,
    Ready(SocketAddr),
    Failed(String),
}

#[derive(Default)]
struct Process {
    child: Option<Child>,
    stopped: bool,
}

async fn supervise(
    target: String,
    process: Arc<Mutex<Process>>,
    status: watch::Sender<Status>,
    forward: fn(&str, u16) -> Command,
) {
    let mut delay = Duration::from_secs(1);
    loop {
        status.send_replace(Status::Starting);
        let start = Instant::now();
        let error = run(&target, &process, &status, forward).await;
        process.lock().unwrap().child = None;
        status.send_replace(Status::Failed(error));
        if start.elapsed() >= Duration::from_secs(30) {
            delay = Duration::from_secs(1);
        }
        time::sleep(delay).await;
        delay = (delay * 2).min(Duration::from_secs(30));
    }
}

async fn run(
    target: &str,
    process: &Mutex<Process>,
    status: &watch::Sender<Status>,
    forward: fn(&str, u16) -> Command,
) -> String {
    let Ok(address) =
        TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).and_then(|socket| socket.local_addr())
    else {
        return "Could not allocate a local port for the SSH tunnel".into();
    };
    let stderr = {
        let mut process = process.lock().unwrap();
        if process.stopped {
            return "SSH tunnel closed".into();
        }
        let Ok(mut child) = forward(target, address.port())
            .kill_on_drop(true)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
        else {
            return "Could not start the SSH tunnel process".into();
        };
        let stderr = child.stderr.take().expect("piped SSH stderr");
        process.child = Some(child);
        stderr
    };
    // Drain stderr throughout the process lifetime. Some SSH proxies hold the
    // pipe open after SSH exits, so limit the time spent collecting the error.
    let mut read = std::pin::pin!(ssh::read_output(stderr));
    let mut monitor = std::pin::pin!(monitor(process, address, status));
    let (result, output) = tokio::select! {
        result = &mut monitor => (
            result,
            time::timeout(Duration::from_millis(250), &mut read).await.ok(),
        ),
        output = &mut read => (monitor.await, Some(output)),
    };
    if let Err(error) = result {
        return error.into();
    }
    let (stderr, _) = output.and_then(Result::ok).unwrap_or_default();
    forward_failure(target, stderr)
}

async fn monitor(
    process: &Mutex<Process>,
    address: SocketAddr,
    status: &watch::Sender<Status>,
) -> Result<(), &'static str> {
    let deadline = Instant::now() + Duration::from_secs(15);
    let mut ready = false;
    loop {
        {
            let mut process = process.lock().unwrap();
            let child = process.child.as_mut().ok_or("SSH tunnel closed")?;
            if child
                .try_wait()
                .map_err(|_| "Could not monitor the SSH tunnel")?
                .is_some()
            {
                return Ok(());
            }
        }
        if !ready {
            if Instant::now() >= deadline {
                return Err("Timed out waiting for the SSH tunnel. Check that the host is reachable over SSH.");
            }
            if time::timeout(Duration::from_millis(100), TcpStream::connect(address))
                .await
                .is_ok_and(|result| result.is_ok())
            {
                ready = true;
                status.send_replace(Status::Ready(address));
            }
        }
        time::sleep(if ready {
            Duration::from_secs(1)
        } else {
            Duration::from_millis(100)
        })
        .await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn listener(_: &str, port: u16) -> Command {
        let mut command = Command::new("python3");
        command.args([
            "-c",
            "import socket, sys, time; s = socket.create_server(('127.0.0.1', int(sys.argv[1]))); time.sleep(30)",
            &port.to_string(),
        ]);
        command
    }

    #[tokio::test]
    async fn shares_a_profile_tunnel_restarts_it_and_releases_its_listener() {
        time::timeout(Duration::from_secs(12), async {
            let tunnels = Tunnels::default();
            let id = Uuid::new_v4();
            let first = tunnels
                .get_or_start(id, || Tunnel::start("test".into(), listener))
                .unwrap();
            let route = first.route();
            let address = route.address().await.unwrap();
            let second = tunnels
                .get_or_start(id, || panic!("profile already has a tunnel"))
                .unwrap();
            drop(first);
            assert!(TcpStream::connect(address).await.is_ok());

            let mut status = route.0.clone();
            status.borrow_and_update();
            second
                .process
                .lock()
                .unwrap()
                .child
                .as_mut()
                .unwrap()
                .start_kill()
                .unwrap();
            status.changed().await.unwrap();
            assert!(matches!(&*status.borrow_and_update(), Status::Failed(_)));
            status.changed().await.unwrap();
            let restarted = route.address().await.unwrap();
            assert!(TcpStream::connect(restarted).await.is_ok());
            status.borrow_and_update();
            drop(second);
            status.changed().await.unwrap_err();
            while TcpStream::connect(restarted).await.is_ok() {
                time::sleep(Duration::from_millis(20)).await;
            }
            assert!(route.address().await.is_err());

            let active = tunnels
                .get_or_start(id, || Tunnel::start("test".into(), listener))
                .unwrap();
            let mut status = active.route().0;
            let address = active.route().address().await.unwrap();
            status.borrow_and_update();
            tunnels.shutdown();
            status.changed().await.unwrap_err();
            while TcpStream::connect(address).await.is_ok() {
                time::sleep(Duration::from_millis(20)).await;
            }
            assert!(tunnels
                .get_or_start(id, || panic!("registry shut down"))
                .is_err());
        })
        .await
        .unwrap();
    }

    #[tokio::test]
    async fn reports_ssh_authentication_failure_before_opening() {
        let tunnel = Tunnel::start("test".into(), |_, _| {
            let mut command = Command::new("sh");
            command.args([
                "-c",
                "printf 'Permission denied (publickey).\\n' >&2; exit 255",
            ]);
            command
        });
        let error = tunnel.route().address().await.unwrap_err();
        assert!(
            error.contains("SSH key authentication did not succeed"),
            "{error}"
        );
    }
}
