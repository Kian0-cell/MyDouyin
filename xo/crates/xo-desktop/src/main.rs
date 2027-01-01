//! XoDouyin Pure-Rust Desktop Shell (`xo-desktop`, Route A).
//!
//! Zero-copy DirectComposition + `xo-player` 4K Super-Resolution / Live HLS+FLV / Dual-DASH
//! video layer underneath a transparent WebView2 1:1 desktop UI overlay, backed by in-process
//! `xo-server` + `xo-providers` + `xo-storage` + `xo-media`.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

#[cfg(target_os = "windows")]
mod dcomp_video;
#[cfg(target_os = "windows")]
mod desktop_api;
mod legacy_import;
#[cfg(target_os = "windows")]
mod window_win;

#[cfg(not(target_os = "windows"))]
fn main() {
    eprintln!("xo-desktop Route A currently targets Windows (DirectComposition + WebView2).");
}

#[cfg(target_os = "windows")]
fn main() {
    use std::net::{IpAddr, Ipv4Addr, SocketAddr};
    use std::sync::Arc;

    use parking_lot::Mutex;
    use tokio::net::TcpListener;
    use tokio::sync::mpsc;
    use xo_protocol::CoreConfig;
    use xo_server::XoCore;

    use crate::dcomp_video::PresenterControl;
    use crate::desktop_api::{build_desktop_router, DesktopState, WindowFlags};
    use crate::legacy_import::{import_legacy_douyin_cookies, legacy_douyin_dir};

    let _ = tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .try_init();

    let rt = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(4)
        .thread_name("xo-desktop-rt")
        .enable_all()
        .build()
        .expect("build tokio runtime");

    let douyin_dir = legacy_douyin_dir();
    let data_dir = douyin_dir.join("xo_rust_data");
    let cache_dir = douyin_dir.join("xo_rust_cache");
    let _ = std::fs::create_dir_all(&data_dir);
    let _ = std::fs::create_dir_all(&cache_dir);

    let presenter_ctrl = PresenterControl::new(1360, 820);
    let (cmd_tx, cmd_rx) = mpsc::unbounded_channel();
    let window_flags = Arc::new(Mutex::new(WindowFlags::default()));

    let (core, desktop, ui_url) = rt.block_on(async {
        let core = XoCore::start(&data_dir, &cache_dir, CoreConfig::default())
            .await
            .expect("XoCore::start failed");

        // Seamlessly inherit existing Go desktop Douyin cookies so user is logged in immediately!
        let imported = import_legacy_douyin_cookies(&core.state().storage, &douyin_dir);
        tracing::info!("xo-desktop: imported {imported} legacy Douyin cookies from {:?}", douyin_dir);

        let desktop = DesktopState::new(
            core.clone(),
            presenter_ctrl.clone(),
            cmd_tx,
            window_flags.clone(),
            douyin_dir.clone(),
        );
        let router = build_desktop_router(desktop.clone());

        let listener = TcpListener::bind(SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 0))
            .await
            .expect("bind desktop UI loopback listener");
        let port = listener.local_addr().expect("local_addr").port();
        let ui_url = format!("http://127.0.0.1:{port}/");

        tokio::spawn(async move {
            if let Err(e) = axum::serve(listener, router).await {
                tracing::error!("xo-desktop HTTP server exited: {e}");
            }
        });

        (core, desktop, ui_url)
    });

    if let Err(e) = window_win::run_desktop_window(
        ui_url,
        presenter_ctrl,
        desktop.clone(),
        cmd_rx,
        window_flags,
    ) {
        eprintln!("[xo-desktop] fatal error: {e}");
    }

    desktop.close_all_sessions();
    core.stop();
}
