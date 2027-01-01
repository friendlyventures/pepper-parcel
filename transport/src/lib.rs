//! Only the authenticated Iroh byte stream crosses into Go via a private
//! socket pair. No listener, additional executable or shared pointers.
//! Adapted from friendlyventures/pepper-rss (MIT). Renamed Parcel exports.
use iroh::{
    Endpoint, EndpointAddr, EndpointId, RelayMode, RelayUrl, defaults::prod, endpoint::presets,
};
use std::{
    env,
    os::{fd::IntoRawFd, unix::net::UnixStream},
    time::Duration,
};
use tokio::{
    io::{AsyncWriteExt, copy},
    runtime::Builder,
    time::timeout,
};

const ALPN: &[u8] = b"pepper/bot/1";

// Relay parsing adapted from friendlyventures/pepper, examples/bots/rust/src/main.rs
// (Apache-2.0). Modified to return Option and configure a socket-pair worker.
fn relays(custom: Option<&str>) -> Option<Vec<RelayUrl>> {
    let Some(list) = custom else {
        return Some(vec![
            prod::default_na_east_relay().url,
            prod::default_na_west_relay().url,
        ]);
    };
    list.split(',')
        .map(|part| {
            let text = part.trim();
            let authority = text.strip_prefix("https://")?.split('/').next()?;
            if authority.is_empty()
                || authority.ends_with(':')
                || authority.contains(['@', '%'])
                || text.split('%').skip(1).any(|part| {
                    part.as_bytes()
                        .get(..2)
                        .is_none_or(|digits| !digits.iter().all(u8::is_ascii_hexdigit))
                })
                || text.contains(['?', '#', '\\'])
                || text.chars().any(|c| c.is_whitespace() || c.is_control())
            {
                return None;
            }
            let url: RelayUrl = text.parse().ok()?;
            url.host()?;
            if url.port() == Some(0) {
                return None;
            }
            if let Some(domain) = url.domain() {
                let domain = domain.strip_suffix('.').unwrap_or(domain);
                if domain.len() > 253
                    || domain.split('.').any(|label| {
                        label.is_empty()
                            || label.len() > 63
                            || label.starts_with('-')
                            || label.ends_with('-')
                            || !label
                                .bytes()
                                .all(|b| b.is_ascii_alphanumeric() || b == b'-')
                    })
                {
                    return None;
                }
            }
            Some(url)
        })
        .collect()
}

fn config() -> Option<(EndpointId, Vec<RelayUrl>)> {
    let id = env::var("PEPPER_NODE_ID").ok()?;
    let node: EndpointId = id.parse().ok()?;
    if id.len() != 64 || node.to_string() != id {
        return None;
    }
    let custom = match env::var("PEPPER_RELAY_URLS") {
        Ok(value) => Some(value),
        Err(env::VarError::NotPresent) => None,
        Err(_) => return None,
    };
    Some((node, relays(custom.as_deref())?))
}

#[unsafe(no_mangle)]
pub extern "C" fn parcel_valid_route() -> bool {
    config().is_some()
}

// Go owns the returned descriptor. Closing it ends both copies. The first
// byte is local status, so the caller can wait for identity verification.
#[unsafe(no_mangle)]
pub extern "C" fn parcel_dial() -> i32 {
    let Some((node, routes)) = config() else {
        return -1;
    };
    let Ok((local, remote)) = UnixStream::pair() else {
        return -1;
    };
    if remote.set_nonblocking(true).is_err() {
        return -1;
    }
    let task = move || {
        let Ok(rt) = Builder::new_multi_thread()
            .worker_threads(2)
            .enable_all()
            .build()
        else {
            return;
        };
        rt.block_on(async {
            let Ok(mut sock) = tokio::net::UnixStream::from_std(remote) else {
                return;
            };
            let Ok(endpoint) = Endpoint::builder(presets::Minimal)
                .relay_mode(RelayMode::custom(routes.iter().cloned()))
                .bind()
                .await
            else {
                return;
            };
            let addr = routes
                .into_iter()
                .fold(EndpointAddr::new(node), EndpointAddr::with_relay_url);
            let Ok(Ok(conn)) = timeout(Duration::from_secs(30), endpoint.connect(addr, ALPN)).await
            else {
                return;
            };
            if conn.remote_id() != node || conn.alpn() != ALPN {
                let _ = sock.write_all(&[0]).await;
                return;
            }
            let Ok((mut tx, mut rx)) = conn.open_bi().await else {
                return;
            };
            if sock.write_all(&[1]).await.is_err() {
                return;
            }
            let (mut read, mut write) = sock.split();
            tokio::select! {
                _ = copy(&mut read, &mut tx) => {}
                _ = copy(&mut rx, &mut write) => {}
            }
            conn.close(0u32.into(), b"");
            endpoint.close().await;
        });
    };
    if std::thread::Builder::new().spawn(task).is_err() {
        return -1;
    }
    local.into_raw_fd()
}
