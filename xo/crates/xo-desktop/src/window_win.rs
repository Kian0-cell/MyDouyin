//! Native Windows Frameless Shell + DirectComposition + WebView2 CompositionController +
//! System Tray + Boss Key + Native Login Popup (`windows-rs` + `webview2-com`).

#![cfg(target_os = "windows")]

use std::cell::RefCell;
use std::path::PathBuf;
use std::sync::atomic::Ordering;
use std::sync::Arc;
use std::time::Duration;

use parking_lot::Mutex;
use tokio::sync::mpsc;
use webview2_com::Microsoft::Web::WebView2::Win32::{
    CreateCoreWebView2EnvironmentWithOptions, ICoreWebView2, ICoreWebView2CompositionController,
    ICoreWebView2Controller, ICoreWebView2Controller2, ICoreWebView2CookieList,
    ICoreWebView2Environment, ICoreWebView2Environment3, ICoreWebView2_2, COREWEBVIEW2_COLOR,
    COREWEBVIEW2_MOUSE_EVENT_KIND, COREWEBVIEW2_MOUSE_EVENT_KIND_HORIZONTAL_WHEEL,
    COREWEBVIEW2_MOUSE_EVENT_KIND_LEAVE, COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_DOUBLE_CLICK,
    COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_DOWN, COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_UP,
    COREWEBVIEW2_MOUSE_EVENT_KIND_MIDDLE_BUTTON_DOWN,
    COREWEBVIEW2_MOUSE_EVENT_KIND_MIDDLE_BUTTON_UP, COREWEBVIEW2_MOUSE_EVENT_KIND_MOVE,
    COREWEBVIEW2_MOUSE_EVENT_KIND_RIGHT_BUTTON_DOWN, COREWEBVIEW2_MOUSE_EVENT_KIND_RIGHT_BUTTON_UP,
    COREWEBVIEW2_MOUSE_EVENT_KIND_WHEEL, COREWEBVIEW2_MOUSE_EVENT_VIRTUAL_KEYS,
};
use webview2_com::{
    CreateCoreWebView2CompositionControllerCompletedHandler,
    CreateCoreWebView2ControllerCompletedHandler, CreateCoreWebView2EnvironmentCompletedHandler,
    GetCookiesCompletedHandler,
};
use windows::core::{w, Interface, IUnknown, PCWSTR, PWSTR};
use windows::Win32::Foundation::{HINSTANCE, HWND, LPARAM, LRESULT, POINT, RECT, WPARAM};
use windows::Win32::Graphics::Dwm::{
    DwmExtendFrameIntoClientArea, DwmSetWindowAttribute, DWMWA_WINDOW_CORNER_PREFERENCE,
    DWMWCP_ROUND,
};
use windows::Win32::Graphics::Gdi::{
    GetMonitorInfoW, MonitorFromWindow, ScreenToClient, MONITORINFO, MONITOR_DEFAULTTONEAREST,
};
use windows::Win32::System::Com::{CoInitializeEx, COINIT_APARTMENTTHREADED};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::Controls::MARGINS;
use windows::Win32::UI::HiDpi::{
    SetProcessDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    RegisterHotKey, ReleaseCapture, UnregisterHotKey, HOT_KEY_MODIFIERS, MOD_ALT,
};
use windows::Win32::UI::Shell::{
    Shell_NotifyIconW, NIF_ICON, NIF_MESSAGE, NIF_TIP, NIM_ADD, NIM_DELETE, NOTIFYICONDATAW,
};
use windows::Win32::UI::WindowsAndMessaging::{
    AppendMenuW, CreatePopupMenu, CreateWindowExW, DefWindowProcW, DestroyMenu, DestroyWindow,
    DispatchMessageW, GetClientRect, GetCursorPos, GetMessageW, GetWindowLongW, GetWindowRect,
    IsWindowVisible, IsZoomed, KillTimer, LoadCursorW, LoadIconW, PostQuitMessage,
    RegisterClassExW, SendMessageW, SetCursor, SetForegroundWindow, SetTimer, SetWindowLongW,
    SetWindowPos, ShowWindow, TrackPopupMenu, TranslateMessage, CW_USEDEFAULT, GWL_STYLE,
    HCURSOR, HTBOTTOM, HTBOTTOMLEFT, HTBOTTOMRIGHT, HTCAPTION, HTCLIENT, HTLEFT, HTRIGHT, HTTOP,
    HTTOPLEFT, HTTOPRIGHT, HWND_NOTOPMOST, HWND_TOPMOST, IDC_ARROW, IDI_APPLICATION, MF_STRING,
    MSG, NCCALCSIZE_PARAMS, SWP_FRAMECHANGED, SWP_NOMOVE, SWP_NOSIZE, SW_HIDE,
    SW_MAXIMIZE, SW_MINIMIZE, SW_RESTORE, SW_SHOW, TPM_BOTTOMALIGN, TPM_LEFTALIGN,
    TPM_RETURNCMD, WM_APP, WM_CLOSE, WM_DESTROY, WM_HOTKEY, WM_LBUTTONDBLCLK, WM_LBUTTONDOWN,
    WM_LBUTTONUP, WM_MBUTTONDOWN, WM_MBUTTONUP, WM_MOUSEHWHEEL, WM_MOUSEMOVE,
    WM_MOUSEWHEEL, WM_NCCALCSIZE, WM_NCHITTEST, WM_NCLBUTTONDOWN, WM_RBUTTONDOWN, WM_RBUTTONUP,
    WM_SETCURSOR, WM_SIZE, WM_TIMER, WNDCLASSEXW, WS_CLIPCHILDREN, WS_MAXIMIZEBOX,
    WS_MINIMIZEBOX, WS_OVERLAPPEDWINDOW, WS_POPUP, WS_SYSMENU, WS_THICKFRAME,
};

use crate::dcomp_video::{DCompHost, PresenterControl};
use crate::desktop_api::{DesktopState, WindowCommand, WindowFlags};
use crate::legacy_import::LegacyCookieEntry;

const WM_MOUSELEAVE: u32 = 0x02A3;
const WM_TRAY_ICON: u32 = WM_APP + 10;
const TIMER_CMD_POLL: usize = 1;
const TIMER_LOGIN_COOKIE: usize = 2;
const HOTKEY_BOSS_ID: i32 = 1;

struct LoginPopupState {
    hwnd: HWND,
    controller: Option<ICoreWebView2Controller>,
    webview: Option<ICoreWebView2>,
}

struct MainWindowState {
    hwnd: HWND,
    ui_url: String,
    dcomp: DCompHost,
    presenter_ctrl: Arc<PresenterControl>,
    desktop: Arc<DesktopState>,
    cmd_rx: mpsc::UnboundedReceiver<WindowCommand>,
    flags: Arc<Mutex<WindowFlags>>,
    env: Option<ICoreWebView2Environment>,
    controller: Option<ICoreWebView2Controller>,
    comp_controller: Option<ICoreWebView2CompositionController>,
    webview: Option<ICoreWebView2>,
    saved_rect: Option<RECT>,
    saved_style: i32,
    pip_saved_rect: Option<RECT>,
    login_popup: Option<LoginPopupState>,
    tray_added: bool,
}

thread_local! {
    static MAIN_STATE: RefCell<Option<Box<MainWindowState>>> = const { RefCell::new(None) };
}

pub fn run_desktop_window(
    ui_url: String,
    presenter_ctrl: Arc<PresenterControl>,
    desktop: Arc<DesktopState>,
    cmd_rx: mpsc::UnboundedReceiver<WindowCommand>,
    flags: Arc<Mutex<WindowFlags>>,
) -> Result<(), String> {
    unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
        let _ = CoInitializeEx(None, COINIT_APARTMENTTHREADED);
    }

    let hinstance = unsafe { GetModuleHandleW(None).map_err(|e| format!("GetModuleHandleW: {e}"))? };
    let class_name = w!("XoDouyinRustMainWindow");
    let login_class = w!("XoDouyinRustLoginPopup");

    let wc = WNDCLASSEXW {
        cbSize: std::mem::size_of::<WNDCLASSEXW>() as u32,
        lpfnWndProc: Some(main_wnd_proc),
        hInstance: HINSTANCE(hinstance.0),
        hCursor: unsafe { LoadCursorW(None, IDC_ARROW).unwrap_or_default() },
        hIcon: unsafe { LoadIconW(None, IDI_APPLICATION).unwrap_or_default() },
        lpszClassName: class_name,
        ..Default::default()
    };
    unsafe { RegisterClassExW(&wc) };

    let wc_login = WNDCLASSEXW {
        cbSize: std::mem::size_of::<WNDCLASSEXW>() as u32,
        lpfnWndProc: Some(login_wnd_proc),
        hInstance: HINSTANCE(hinstance.0),
        hCursor: unsafe { LoadCursorW(None, IDC_ARROW).unwrap_or_default() },
        hIcon: unsafe { LoadIconW(None, IDI_APPLICATION).unwrap_or_default() },
        lpszClassName: login_class,
        ..Default::default()
    };
    unsafe { RegisterClassExW(&wc_login) };

    let init_w = 1360i32;
    let init_h = 820i32;
    let style = WS_POPUP | WS_THICKFRAME | WS_MINIMIZEBOX | WS_MAXIMIZEBOX | WS_SYSMENU | WS_CLIPCHILDREN;
    let hwnd = unsafe {
        CreateWindowExW(
            Default::default(),
            class_name,
            w!("XoDouyin"),
            style,
            CW_USEDEFAULT,
            CW_USEDEFAULT,
            init_w,
            init_h,
            None,
            None,
            HINSTANCE(hinstance.0),
            None,
        )
        .map_err(|e| format!("CreateWindowExW: {e}"))?
    };

    // Enable Windows 11 native rounded corners + subtle DWM drop shadow
    unsafe {
        let corner = DWMWCP_ROUND;
        let _ = DwmSetWindowAttribute(
            hwnd,
            DWMWA_WINDOW_CORNER_PREFERENCE,
            (&corner as *const _) as *const _,
            std::mem::size_of_val(&corner) as u32,
        );
        let margins = MARGINS {
            cxLeftWidth: 1,
            cxRightWidth: 1,
            cyTopHeight: 1,
            cyBottomHeight: 1,
        };
        let _ = DwmExtendFrameIntoClientArea(hwnd, &margins);
    }

    let mut rc = RECT::default();
    unsafe {
        let _ = GetClientRect(hwnd, &mut rc);
    }
    let cw = (rc.right - rc.left).max(2) as u32;
    let ch = (rc.bottom - rc.top).max(2) as u32;
    presenter_ctrl.set_window_size(cw, ch);

    let dcomp = DCompHost::new(hwnd, cw, ch)?;

    // Spawn high-precision D3D11 DirectComposition presenter thread (0-copy 4K 60-144fps!)
    let presenter_arc = dcomp.presenter.clone();
    let pctrl_bg = presenter_ctrl.clone();
    let present_thread = std::thread::Builder::new()
        .name("xo-dcomp-present".into())
        .spawn(move || {
            while !pctrl_bg.stop.load(Ordering::Relaxed) {
                let presented = {
                    let mut p = presenter_arc.lock();
                    p.tick_present(&pctrl_bg).unwrap_or(false)
                };
                if !presented {
                    std::thread::sleep(Duration::from_millis(4));
                } else {
                    std::thread::sleep(Duration::from_millis(1));
                }
            }
        })
        .ok();

    let tray_added = add_tray_icon(hwnd);
    unsafe {
        // Boss Key: Alt + Q toggles window visibility instantly
        let _ = RegisterHotKey(hwnd, HOTKEY_BOSS_ID, HOT_KEY_MODIFIERS(MOD_ALT.0), b'Q' as u32);
        let _ = SetTimer(hwnd, TIMER_CMD_POLL, 16, None);
    }

    let state = Box::new(MainWindowState {
        hwnd,
        ui_url,
        dcomp,
        presenter_ctrl: presenter_ctrl.clone(),
        desktop: desktop.clone(),
        cmd_rx,
        flags,
        env: None,
        controller: None,
        comp_controller: None,
        webview: None,
        saved_rect: None,
        saved_style: style.0 as i32,
        pip_saved_rect: None,
        login_popup: None,
        tray_added,
    });

    MAIN_STATE.with(|slot| {
        *slot.borrow_mut() = Some(state);
    });

    init_webview2_composition(hwnd)?;

    unsafe {
        let _ = ShowWindow(hwnd, SW_SHOW);
        let mut msg = MSG::default();
        while GetMessageW(&mut msg, None, 0, 0).as_bool() {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }

    presenter_ctrl.stop.store(true, Ordering::SeqCst);
    desktop.close_all_sessions();
    if let Some(t) = present_thread {
        let _ = t.join();
    }
    MAIN_STATE.with(|slot| {
        *slot.borrow_mut() = None;
    });
    Ok(())
}

fn webview_user_data_dir() -> PathBuf {
    let base = std::env::var("LOCALAPPDATA")
        .map(PathBuf::from)
        .unwrap_or_else(|_| PathBuf::from("."));
    let dir = base.join("XoDouyin").join("WebView2Rust");
    let _ = std::fs::create_dir_all(&dir);
    dir
}

fn init_webview2_composition(hwnd: HWND) -> Result<(), String> {
    let user_data = webview_user_data_dir();
    let user_data_w: Vec<u16> = user_data
        .to_string_lossy()
        .encode_utf16()
        .chain(std::iter::once(0))
        .collect();

    let env_handler = CreateCoreWebView2EnvironmentCompletedHandler::create(Box::new(
        move |hr, env_opt| {
            if hr.is_err() {
                eprintln!("[xo-desktop] WebView2 env init failed: {hr:?}");
                return Ok(());
            }
            let Some(env) = env_opt else {
                return Ok(());
            };
            let env3: ICoreWebView2Environment3 = match env.cast() {
                Ok(e3) => e3,
                Err(e) => {
                    eprintln!("[xo-desktop] WebView2 cast Environment3 failed: {e}");
                    return Ok(());
                }
            };
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow_mut().as_mut() {
                    st.env = Some(env.clone());
                }
            });

            let comp_handler =
                CreateCoreWebView2CompositionControllerCompletedHandler::create(Box::new(
                    move |hr2, comp_opt| {
                        if hr2.is_err() {
                            eprintln!("[xo-desktop] WebView2 CompositionController failed: {hr2:?}");
                            return Ok(());
                        }
                        let Some(comp) = comp_opt else {
                            return Ok(());
                        };
                        let ctrl: ICoreWebView2Controller = match comp.cast() {
                            Ok(c) => c,
                            Err(_) => return Ok(()),
                        };
                        // CRITICAL: Transparent background so DirectComposition 4K video shines through!
                        if let Ok(ctrl2) = ctrl.cast::<ICoreWebView2Controller2>() {
                            unsafe {
                                let _ = ctrl2.SetDefaultBackgroundColor(COREWEBVIEW2_COLOR {
                                    A: 0,
                                    R: 0,
                                    G: 0,
                                    B: 0,
                                });
                            }
                        }

                        MAIN_STATE.with(|slot| {
                            let mut borrow = slot.borrow_mut();
                            let Some(st) = borrow.as_mut() else { return };
                            if let Ok(visual_unk) = st.dcomp.ui_visual.cast::<IUnknown>() {
                                unsafe {
                                    let _ = comp.SetRootVisualTarget(&visual_unk);
                                }
                                st.dcomp.commit();
                            }
                            let mut rc = RECT::default();
                            unsafe {
                                let _ = GetClientRect(st.hwnd, &mut rc);
                                let _ = ctrl.SetBounds(rc);
                                let _ = ctrl.SetIsVisible(true);
                            }
                            if let Ok(wv) = unsafe { ctrl.CoreWebView2() } {
                                let url_w: Vec<u16> = st
                                    .ui_url
                                    .encode_utf16()
                                    .chain(std::iter::once(0))
                                    .collect();
                                unsafe {
                                    let _ = wv.Navigate(PCWSTR(url_w.as_ptr()));
                                }
                                st.webview = Some(wv);
                            }
                            st.controller = Some(ctrl);
                            st.comp_controller = Some(comp);
                        });
                        Ok(())
                    },
                ));

            unsafe {
                let _ = env3.CreateCoreWebView2CompositionController(hwnd, &comp_handler);
            }
            Ok(())
        },
    ));

    unsafe {
        CreateCoreWebView2EnvironmentWithOptions(
            PCWSTR::null(),
            PCWSTR(user_data_w.as_ptr()),
            None,
            &env_handler,
        )
        .map_err(|e| format!("CreateCoreWebView2EnvironmentWithOptions: {e}"))?;
    }
    Ok(())
}

fn open_douyin_login_popup(st: &mut MainWindowState) {
    if let Some(ref p) = st.login_popup {
        unsafe {
            let _ = ShowWindow(p.hwnd, SW_SHOW);
            let _ = SetForegroundWindow(p.hwnd);
        }
        return;
    }
    let Some(env) = st.env.clone() else {
        return;
    };
    let hinstance = unsafe { GetModuleHandleW(None).unwrap_or_default() };
    let Ok(popup_hwnd) = (unsafe {
        CreateWindowExW(
            Default::default(),
            w!("XoDouyinRustLoginPopup"),
            w!("登录抖音账号 — 登录成功后自动同步并关闭"),
            WS_OVERLAPPEDWINDOW,
            CW_USEDEFAULT,
            CW_USEDEFAULT,
            1060,
            740,
            st.hwnd,
            None,
            HINSTANCE(hinstance.0),
            None,
        )
    }) else {
        return;
    };

    st.login_popup = Some(LoginPopupState {
        hwnd: popup_hwnd,
        controller: None,
        webview: None,
    });

    let handler = CreateCoreWebView2ControllerCompletedHandler::create(Box::new(
        move |hr, ctrl_opt| {
            if hr.is_err() {
                return Ok(());
            }
            let Some(ctrl) = ctrl_opt else { return Ok(()) };
            let mut rc = RECT::default();
            unsafe {
                let _ = GetClientRect(popup_hwnd, &mut rc);
                let _ = ctrl.SetBounds(rc);
                let _ = ctrl.SetIsVisible(true);
            }
            let wv = unsafe { ctrl.CoreWebView2().ok() };
            if let Some(ref w) = wv {
                unsafe {
                    let _ = w.Navigate(w!("https://www.douyin.com/"));
                }
            }
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow_mut().as_mut() {
                    if let Some(p) = st.login_popup.as_mut() {
                        p.controller = Some(ctrl);
                        p.webview = wv;
                    }
                }
            });
            unsafe {
                let _ = SetTimer(popup_hwnd, TIMER_LOGIN_COOKIE, 1500, None);
            }
            Ok(())
        },
    ));

    unsafe {
        let _ = env.CreateCoreWebView2Controller(popup_hwnd, &handler);
        let _ = ShowWindow(popup_hwnd, SW_SHOW);
    }
}

fn poll_login_popup_cookies() {
    let wv2_opt: Option<(HWND, ICoreWebView2_2, Arc<DesktopState>)> = MAIN_STATE.with(|slot| {
        let borrow = slot.borrow();
        let st = borrow.as_ref()?;
        let p = st.login_popup.as_ref()?;
        let wv = p.webview.as_ref()?;
        let wv2: ICoreWebView2_2 = wv.cast().ok()?;
        Some((p.hwnd, wv2, st.desktop.clone()))
    });
    let Some((popup_hwnd, wv2, desktop)) = wv2_opt else {
        return;
    };
    let Ok(mgr) = (unsafe { wv2.CookieManager() }) else {
        return;
    };
    let handler = GetCookiesCompletedHandler::create(Box::new(
        move |hr, list_opt: Option<ICoreWebView2CookieList>| {
            if hr.is_err() {
                return Ok(());
            }
            let Some(list) = list_opt else { return Ok(()) };
            let mut count = 0u32;
            let _ = unsafe { list.Count(&mut count) };
            let mut entries = Vec::with_capacity(count as usize);
            let mut has_session = false;
            for i in 0..count {
                let Ok(c) = (unsafe { list.GetValueAtIndex(i) }) else {
                    continue;
                };
                let name = take_pwstr(|p| unsafe { c.Name(p) });
                let value = take_pwstr(|p| unsafe { c.Value(p) });
                let domain = take_pwstr(|p| unsafe { c.Domain(p) });
                let path = take_pwstr(|p| unsafe { c.Path(p) });
                let mut expires = 0.0f64;
                let _ = unsafe { c.Expires(&mut expires) };
                if (name == "sessionid" || name == "sid_guard" || name == "sessionid_ss")
                    && !value.is_empty()
                {
                    has_session = true;
                }
                entries.push(LegacyCookieEntry {
                    name,
                    value,
                    domain,
                    path,
                    expires,
                });
            }
            if has_session {
                desktop.on_login_cookies_captured(entries);
                unsafe {
                    let _ = KillTimer(popup_hwnd, TIMER_LOGIN_COOKIE);
                    let _ = DestroyWindow(popup_hwnd);
                }
            }
            Ok(())
        },
    ));
    unsafe {
        let _ = mgr.GetCookies(w!("https://www.douyin.com"), &handler);
    }
}

fn take_pwstr<F: FnOnce(*mut PWSTR) -> windows::core::Result<()>>(f: F) -> String {
    let mut ptr = PWSTR::null();
    if f(&mut ptr).is_err() || ptr.is_null() {
        return String::new();
    }
    let s = unsafe { ptr.to_string().unwrap_or_default() };
    unsafe {
        windows::Win32::System::Com::CoTaskMemFree(Some(ptr.0 as *const _));
    }
    s
}

fn process_window_commands(st: &mut MainWindowState) {
    while let Ok(cmd) = st.cmd_rx.try_recv() {
        match cmd {
            WindowCommand::Minimize => unsafe {
                let _ = ShowWindow(st.hwnd, SW_MINIMIZE);
            },
            WindowCommand::ToggleMaximize => {
                let zoomed = unsafe { IsZoomed(st.hwnd).as_bool() };
                unsafe {
                    let _ = ShowWindow(st.hwnd, if zoomed { SW_RESTORE } else { SW_MAXIMIZE });
                }
                st.flags.lock().maximized = !zoomed;
            }
            WindowCommand::Close => unsafe {
                let _ = PostQuitMessage(0);
            },
            WindowCommand::StartDrag => unsafe {
                let _ = ReleaseCapture();
                let _ = SendMessageW(
                    st.hwnd,
                    WM_NCLBUTTONDOWN,
                    WPARAM(HTCAPTION as usize),
                    LPARAM(0),
                );
            },
            WindowCommand::ToggleFullscreen => {
                let mut f = st.flags.lock();
                if !f.fullscreen {
                    let mut r = RECT::default();
                    unsafe {
                        let _ = GetWindowRect(st.hwnd, &mut r);
                        st.saved_rect = Some(r);
                        st.saved_style = GetWindowLongW(st.hwnd, GWL_STYLE);
                        let mon = MonitorFromWindow(st.hwnd, MONITOR_DEFAULTTONEAREST);
                        let mut mi = MONITORINFO {
                            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
                            ..Default::default()
                        };
                        if GetMonitorInfoW(mon, &mut mi).as_bool() {
                            let mr = mi.rcMonitor;
                            let _ = SetWindowLongW(st.hwnd, GWL_STYLE, WS_POPUP.0 as i32);
                            let _ = SetWindowPos(
                                st.hwnd,
                                HWND_TOPMOST,
                                mr.left,
                                mr.top,
                                mr.right - mr.left,
                                mr.bottom - mr.top,
                                SWP_FRAMECHANGED,
                            );
                        }
                    }
                    f.fullscreen = true;
                } else {
                    let pinned = f.pinned;
                    f.fullscreen = false;
                    drop(f);
                    unsafe {
                        let _ = SetWindowLongW(st.hwnd, GWL_STYLE, st.saved_style);
                        if let Some(r) = st.saved_rect.take() {
                            let z = if pinned { HWND_TOPMOST } else { HWND_NOTOPMOST };
                            let _ = SetWindowPos(
                                st.hwnd,
                                z,
                                r.left,
                                r.top,
                                r.right - r.left,
                                r.bottom - r.top,
                                SWP_FRAMECHANGED,
                            );
                        }
                    }
                }
            }
            WindowCommand::SetPinned(pin) => {
                st.flags.lock().pinned = pin;
                unsafe {
                    let _ = SetWindowPos(
                        st.hwnd,
                        if pin { HWND_TOPMOST } else { HWND_NOTOPMOST },
                        0,
                        0,
                        0,
                        0,
                        SWP_NOMOVE | SWP_NOSIZE,
                    );
                }
            }
            WindowCommand::TogglePip => {
                let mut f = st.flags.lock();
                if !f.pip {
                    let mut r = RECT::default();
                    unsafe {
                        let _ = GetWindowRect(st.hwnd, &mut r);
                        st.pip_saved_rect = Some(r);
                        let mon = MonitorFromWindow(st.hwnd, MONITOR_DEFAULTTONEAREST);
                        let mut mi = MONITORINFO {
                            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
                            ..Default::default()
                        };
                        let _ = GetMonitorInfoW(mon, &mut mi);
                        let w = 480;
                        let h = 290;
                        let x = mi.rcWork.right - w - 24;
                        let y = mi.rcWork.bottom - h - 24;
                        let _ = ShowWindow(st.hwnd, SW_RESTORE);
                        let _ = SetWindowPos(st.hwnd, HWND_TOPMOST, x, y, w, h, SWP_FRAMECHANGED);
                    }
                    f.pip = true;
                    f.pinned = true;
                } else {
                    f.pip = false;
                    f.pinned = false;
                    drop(f);
                    if let Some(r) = st.pip_saved_rect.take() {
                        unsafe {
                            let _ = SetWindowPos(
                                st.hwnd,
                                HWND_NOTOPMOST,
                                r.left,
                                r.top,
                                r.right - r.left,
                                r.bottom - r.top,
                                SWP_FRAMECHANGED,
                            );
                        }
                    }
                }
            }
            WindowCommand::OpenDouyinLogin => {
                open_douyin_login_popup(st);
            }
            WindowCommand::OpenLocalFile(slot) => {
                let chosen = pick_local_video_file(st.hwnd);
                *slot.lock() = Some(chosen.unwrap_or_default());
            }
        }
    }
}

fn pick_local_video_file(owner: HWND) -> Option<String> {
    use windows::Win32::UI::Shell::{
        FileOpenDialog, IFileOpenDialog, SIGDN_FILESYSPATH,
    };
    use windows::Win32::System::Com::{CoCreateInstance, CLSCTX_INPROC_SERVER};

    let dialog: IFileOpenDialog =
        unsafe { CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER).ok()? };
    unsafe {
        dialog.Show(owner).ok()?;
        let item = dialog.GetResult().ok()?;
        let pw = item.GetDisplayName(SIGDN_FILESYSPATH).ok()?;
        let path = pw.to_string().ok()?;
        windows::Win32::System::Com::CoTaskMemFree(Some(pw.0 as *const _));
        Some(path)
    }
}

fn add_tray_icon(hwnd: HWND) -> bool {
    let mut nid = NOTIFYICONDATAW {
        cbSize: std::mem::size_of::<NOTIFYICONDATAW>() as u32,
        hWnd: hwnd,
        uID: 1,
        uFlags: NIF_MESSAGE | NIF_ICON | NIF_TIP,
        uCallbackMessage: WM_TRAY_ICON,
        hIcon: unsafe { LoadIconW(None, IDI_APPLICATION).unwrap_or_default() },
        ..Default::default()
    };
    let tip = "XoDouyin (Rust 桌面版)";
    for (i, ch) in tip.encode_utf16().take(nid.szTip.len() - 1).enumerate() {
        nid.szTip[i] = ch;
    }
    unsafe { Shell_NotifyIconW(NIM_ADD, &nid).as_bool() }
}

fn remove_tray_icon(hwnd: HWND) {
    let nid = NOTIFYICONDATAW {
        cbSize: std::mem::size_of::<NOTIFYICONDATAW>() as u32,
        hWnd: hwnd,
        uID: 1,
        ..Default::default()
    };
    unsafe {
        let _ = Shell_NotifyIconW(NIM_DELETE, &nid);
    }
}

fn show_tray_menu(hwnd: HWND) {
    unsafe {
        let Ok(menu) = CreatePopupMenu() else { return };
        let _ = AppendMenuW(menu, MF_STRING, 1001, w!("显示 / 恢复窗口"));
        let _ = AppendMenuW(menu, MF_STRING, 1002, w!("退出 XoDouyin"));
        let mut pt = POINT::default();
        let _ = GetCursorPos(&mut pt);
        let _ = SetForegroundWindow(hwnd);
        let cmd = TrackPopupMenu(
            menu,
            TPM_LEFTALIGN | TPM_BOTTOMALIGN | TPM_RETURNCMD,
            pt.x,
            pt.y,
            0,
            hwnd,
            None,
        );
        let _ = DestroyMenu(menu);
        if cmd.0 == 1001 {
            let _ = ShowWindow(hwnd, SW_SHOW);
            let _ = ShowWindow(hwnd, SW_RESTORE);
            let _ = SetForegroundWindow(hwnd);
        } else if cmd.0 == 1002 {
            let _ = PostQuitMessage(0);
        }
    }
}

fn forward_mouse(
    st: &MainWindowState,
    kind: COREWEBVIEW2_MOUSE_EVENT_KIND,
    wparam: WPARAM,
    lparam: LPARAM,
    is_wheel: bool,
) {
    let Some(comp) = st.comp_controller.as_ref() else {
        return;
    };
    let vk_raw = (wparam.0 & 0xFFFF) as i32;
    let mouse_data = if is_wheel {
        ((wparam.0 >> 16) & 0xFFFF) as u32
    } else {
        0
    };
    let mut pt = POINT {
        x: (lparam.0 & 0xFFFF) as i16 as i32,
        y: ((lparam.0 >> 16) & 0xFFFF) as i16 as i32,
    };
    if is_wheel {
        unsafe {
            let _ = ScreenToClient(st.hwnd, &mut pt);
        }
    }
    unsafe {
        let _ = comp.SendMouseInput(
            kind,
            COREWEBVIEW2_MOUSE_EVENT_VIRTUAL_KEYS(vk_raw),
            mouse_data,
            pt,
        );
    }
}

unsafe extern "system" fn main_wnd_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    unsafe { main_wnd_proc_inner(hwnd, msg, wparam, lparam) }
}

#[allow(unsafe_op_in_unsafe_fn)]
unsafe fn main_wnd_proc_inner(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    match msg {
        WM_NCCALCSIZE => {
            if wparam.0 != 0 {
                let params = &mut *(lparam.0 as *mut NCCALCSIZE_PARAMS);
                if IsZoomed(hwnd).as_bool() {
                    let mon = MonitorFromWindow(hwnd, MONITOR_DEFAULTTONEAREST);
                    let mut mi = MONITORINFO {
                        cbSize: std::mem::size_of::<MONITORINFO>() as u32,
                        ..Default::default()
                    };
                    if GetMonitorInfoW(mon, &mut mi).as_bool() {
                        params.rgrc[0] = mi.rcWork;
                    }
                }
                return LRESULT(0);
            }
            DefWindowProcW(hwnd, msg, wparam, lparam)
        }
        WM_NCHITTEST => {
            let is_fs_or_max = MAIN_STATE.with(|slot| {
                slot.borrow()
                    .as_ref()
                    .is_some_and(|st| st.flags.lock().fullscreen || IsZoomed(hwnd).as_bool())
            });
            if !is_fs_or_max {
                let mut r = RECT::default();
                let _ = GetWindowRect(hwnd, &mut r);
                let x = (lparam.0 & 0xFFFF) as i16 as i32;
                let y = ((lparam.0 >> 16) & 0xFFFF) as i16 as i32;
                let b = 6;
                let left = x < r.left + b;
                let right = x >= r.right - b;
                let top = y < r.top + b;
                let bottom = y >= r.bottom - b;
                if top && left {
                    return LRESULT(HTTOPLEFT as isize);
                }
                if top && right {
                    return LRESULT(HTTOPRIGHT as isize);
                }
                if bottom && left {
                    return LRESULT(HTBOTTOMLEFT as isize);
                }
                if bottom && right {
                    return LRESULT(HTBOTTOMRIGHT as isize);
                }
                if left {
                    return LRESULT(HTLEFT as isize);
                }
                if right {
                    return LRESULT(HTRIGHT as isize);
                }
                if top {
                    return LRESULT(HTTOP as isize);
                }
                if bottom {
                    return LRESULT(HTBOTTOM as isize);
                }
            }
            LRESULT(HTCLIENT as isize)
        }
        WM_SIZE => {
            let mut rc = RECT::default();
            let _ = GetClientRect(hwnd, &mut rc);
            let w = (rc.right - rc.left).max(2) as u32;
            let h = (rc.bottom - rc.top).max(2) as u32;
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow_mut().as_mut() {
                    st.flags.lock().maximized = IsZoomed(hwnd).as_bool();
                    st.presenter_ctrl.set_window_size(w, h);
                    if let Some(ref ctrl) = st.controller {
                        let _ = ctrl.SetBounds(rc);
                    }
                    st.dcomp.commit();
                }
            });
            LRESULT(0)
        }
        WM_SETCURSOR => {
            if (lparam.0 & 0xFFFF) as u32 == HTCLIENT {
                let handled = MAIN_STATE.with(|slot| {
                    if let Some(st) = slot.borrow().as_ref() {
                        if let Some(ref comp) = st.comp_controller {
                            let mut cur = HCURSOR::default();
                            if comp.Cursor(&mut cur).is_ok() && !cur.is_invalid() {
                                SetCursor(cur);
                                return true;
                            }
                        }
                    }
                    false
                });
                if handled {
                    return LRESULT(1);
                }
            }
            DefWindowProcW(hwnd, msg, wparam, lparam)
        }
        WM_MOUSEMOVE => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(st, COREWEBVIEW2_MOUSE_EVENT_KIND_MOVE, wparam, lparam, false);
                }
            });
            LRESULT(0)
        }
        WM_MOUSELEAVE => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(st, COREWEBVIEW2_MOUSE_EVENT_KIND_LEAVE, wparam, lparam, false);
                }
            });
            LRESULT(0)
        }
        WM_LBUTTONDOWN => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_DOWN,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_LBUTTONUP => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_UP,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_LBUTTONDBLCLK => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_LEFT_BUTTON_DOUBLE_CLICK,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_RBUTTONDOWN => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_RIGHT_BUTTON_DOWN,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_RBUTTONUP => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_RIGHT_BUTTON_UP,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_MBUTTONDOWN => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_MIDDLE_BUTTON_DOWN,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_MBUTTONUP => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_MIDDLE_BUTTON_UP,
                        wparam,
                        lparam,
                        false,
                    );
                }
            });
            LRESULT(0)
        }
        WM_MOUSEWHEEL => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(st, COREWEBVIEW2_MOUSE_EVENT_KIND_WHEEL, wparam, lparam, true);
                }
            });
            LRESULT(0)
        }
        WM_MOUSEHWHEEL => {
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    forward_mouse(
                        st,
                        COREWEBVIEW2_MOUSE_EVENT_KIND_HORIZONTAL_WHEEL,
                        wparam,
                        lparam,
                        true,
                    );
                }
            });
            LRESULT(0)
        }
        WM_TIMER => {
            if wparam.0 == TIMER_CMD_POLL {
                MAIN_STATE.with(|slot| {
                    if let Some(st) = slot.borrow_mut().as_mut() {
                        process_window_commands(st);
                    }
                });
            }
            LRESULT(0)
        }
        WM_HOTKEY => {
            if wparam.0 as i32 == HOTKEY_BOSS_ID {
                let vis = IsWindowVisible(hwnd).as_bool();
                if vis {
                    let _ = ShowWindow(hwnd, SW_HIDE);
                    MAIN_STATE.with(|slot| {
                        if let Some(st) = slot.borrow().as_ref() {
                            let sid = st.presenter_ctrl.active_session.load(Ordering::Relaxed);
                            if sid != 0 {
                                xo_player::session_win::pause_session(sid);
                            }
                        }
                    });
                } else {
                    let _ = ShowWindow(hwnd, SW_SHOW);
                    let _ = ShowWindow(hwnd, SW_RESTORE);
                    let _ = SetForegroundWindow(hwnd);
                }
            }
            LRESULT(0)
        }
        WM_TRAY_ICON => {
            let ev = (lparam.0 & 0xFFFF) as u32;
            if ev == WM_LBUTTONUP || ev == WM_LBUTTONDBLCLK {
                let _ = ShowWindow(hwnd, SW_SHOW);
                let _ = ShowWindow(hwnd, SW_RESTORE);
                let _ = SetForegroundWindow(hwnd);
            } else if ev == WM_RBUTTONUP {
                show_tray_menu(hwnd);
            }
            LRESULT(0)
        }
        WM_CLOSE => {
            let _ = DestroyWindow(hwnd);
            LRESULT(0)
        }
        WM_DESTROY => {
            let _ = KillTimer(hwnd, TIMER_CMD_POLL);
            let _ = UnregisterHotKey(hwnd, HOTKEY_BOSS_ID);
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow().as_ref() {
                    if st.tray_added {
                        remove_tray_icon(hwnd);
                    }
                }
            });
            PostQuitMessage(0);
            LRESULT(0)
        }
        _ => DefWindowProcW(hwnd, msg, wparam, lparam),
    }
}

#[allow(unsafe_op_in_unsafe_fn)]
unsafe extern "system" fn login_wnd_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    match msg {
        WM_SIZE => {
            let mut rc = RECT::default();
            let _ = GetClientRect(hwnd, &mut rc);
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow_mut().as_mut() {
                    if let Some(p) = st.login_popup.as_mut() {
                        if let Some(ref c) = p.controller {
                            let _ = c.SetBounds(rc);
                        }
                    }
                }
            });
            LRESULT(0)
        }
        WM_TIMER => {
            if wparam.0 == TIMER_LOGIN_COOKIE {
                poll_login_popup_cookies();
            }
            LRESULT(0)
        }
        WM_DESTROY => {
            let _ = KillTimer(hwnd, TIMER_LOGIN_COOKIE);
            MAIN_STATE.with(|slot| {
                if let Some(st) = slot.borrow_mut().as_mut() {
                    st.login_popup = None;
                }
            });
            LRESULT(0)
        }
        _ => DefWindowProcW(hwnd, msg, wparam, lparam),
    }
}
