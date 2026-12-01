//! Native Windows transparent, click-through, topmost overlay excluded from capture (`WDA_EXCLUDEFROMCAPTURE`).

use std::cell::RefCell;
use std::sync::mpsc::{Receiver, Sender};

use windows::core::PCWSTR;
use windows::Win32::Foundation::{COLORREF, HINSTANCE, HWND, LPARAM, LRESULT, POINT, SIZE, WPARAM};
use windows::Win32::Graphics::Gdi::{
    CreateCompatibleDC, CreateDIBSection, DeleteDC, DeleteObject, SelectObject, AC_SRC_ALPHA, AC_SRC_OVER, BI_RGB, BITMAPINFO, BITMAPINFOHEADER, BLENDFUNCTION, DIB_RGB_COLORS,
};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::Input::KeyboardAndMouse::{GetKeyState, VK_CONTROL};
use windows::Win32::UI::WindowsAndMessaging::{
    CreateWindowExW, DefWindowProcW, DestroyWindow, DispatchMessageW, GetSystemMetrics, GetWindowLongW, PeekMessageW, RegisterClassW, SetWindowDisplayAffinity, SetWindowLongW,
    ShowWindow, TranslateMessage, UpdateLayeredWindow, GWL_EXSTYLE, MSG, PM_REMOVE, SM_CXSCREEN, SM_CYSCREEN, SW_SHOWNOACTIVATE, ULW_ALPHA, WDA_EXCLUDEFROMCAPTURE,
    WM_CHAR, WM_KEYDOWN, WM_LBUTTONDOWN, WM_LBUTTONUP, WM_MOUSEMOVE, WM_MOUSEWHEEL, WNDCLASSW, WS_EX_LAYERED, WS_EX_TOOLWINDOW, WS_EX_TOPMOST, WS_EX_TRANSPARENT, WS_POPUP,
};

use crate::overlay::render::render_overlay;
use crate::overlay::{OverlayCommand, OverlayState};
use crate::protocol::OverlayEventKind;

const BACKEND: &str = "windows-dwm-excluded";

struct WinOverlayContext {
    state: OverlayState,
    events: Sender<OverlayEventKind>,
    dirty: bool,
    hwnd: HWND,
}

thread_local! {
    static CTX: RefCell<Option<WinOverlayContext>> = const { RefCell::new(None) };
}

fn loword(val: usize) -> i16 {
    (val & 0xFFFF) as i16
}
fn hiword(val: usize) -> i16 {
    ((val >> 16) & 0xFFFF) as i16
}

fn update_click_through(hwnd: HWND, interactive: bool) {
    unsafe {
        let style = GetWindowLongW(hwnd, GWL_EXSTYLE);
        let next = if interactive {
            style & !(WS_EX_TRANSPARENT.0 as i32)
        } else {
            style | (WS_EX_TRANSPARENT.0 as i32)
        };
        let _ = SetWindowLongW(hwnd, GWL_EXSTYLE, next);
    }
}

unsafe extern "system" fn wnd_proc(hwnd: HWND, msg: u32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    match msg {
        WM_LBUTTONDOWN => {
            let x = loword(lparam.0 as usize) as f32;
            let y = hiword(lparam.0 as usize) as f32;
            CTX.with(|cell| {
                if let Some(ctx) = cell.borrow_mut().as_mut() {
                    let was = ctx.state.interactive;
                    let evs = ctx.state.on_pointer_down(x, y, BACKEND);
                    if ctx.state.interactive != was {
                        update_click_through(ctx.hwnd, ctx.state.interactive);
                    }
                    for ev in evs {
                        let _ = ctx.events.send(ev);
                    }
                    ctx.dirty = true;
                }
            });
            LRESULT(0)
        }
        WM_MOUSEMOVE => {
            let x = loword(lparam.0 as usize) as f32;
            let y = hiword(lparam.0 as usize) as f32;
            CTX.with(|cell| {
                if let Some(ctx) = cell.borrow_mut().as_mut() {
                    if ctx.state.on_pointer_move(x, y) {
                        ctx.dirty = true;
                    }
                }
            });
            LRESULT(0)
        }
        WM_LBUTTONUP => {
            CTX.with(|cell| {
                if let Some(ctx) = cell.borrow_mut().as_mut() {
                    for ev in ctx.state.on_pointer_up(BACKEND) {
                        let _ = ctx.events.send(ev);
                    }
                    ctx.dirty = true;
                }
            });
            LRESULT(0)
        }
        WM_MOUSEWHEEL => {
            let delta = hiword(wparam.0) as i32;
            CTX.with(|cell| {
                if let Some(ctx) = cell.borrow_mut().as_mut() {
                    ctx.state.adjust_size(if delta > 0 { 1 } else { -1 });
                    ctx.dirty = true;
                }
            });
            LRESULT(0)
        }
        WM_CHAR => {
            if let Some(ch) = char::from_u32(wparam.0 as u32) {
                let ctrl = unsafe { (GetKeyState(VK_CONTROL.0 as i32) as u16 & 0x8000) != 0 };
                CTX.with(|cell| {
                    if let Some(ctx) = cell.borrow_mut().as_mut() {
                        let was = ctx.state.interactive;
                        for ev in ctx.state.on_key_char(ch, ctrl, BACKEND) {
                            let _ = ctx.events.send(ev);
                        }
                        if ctx.state.interactive != was {
                            update_click_through(ctx.hwnd, ctx.state.interactive);
                        }
                        ctx.dirty = true;
                    }
                });
            }
            LRESULT(0)
        }
        WM_KEYDOWN => {
            // Handle Escape (0x1B) and Ctrl+Z/Y when WM_CHAR is suppressed
            let vk = wparam.0 as u32;
            let ctrl = unsafe { (GetKeyState(VK_CONTROL.0 as i32) as u16 & 0x8000) != 0 };
            let ch = match vk {
                0x1B => Some('\u{1b}'),
                0x5A if ctrl => Some('z'),
                0x59 if ctrl => Some('y'),
                _ => None,
            };
            if let Some(c) = ch {
                CTX.with(|cell| {
                    if let Some(ctx) = cell.borrow_mut().as_mut() {
                        let was = ctx.state.interactive;
                        for ev in ctx.state.on_key_char(c, ctrl, BACKEND) {
                            let _ = ctx.events.send(ev);
                        }
                        if ctx.state.interactive != was {
                            update_click_through(ctx.hwnd, ctx.state.interactive);
                        }
                        ctx.dirty = true;
                    }
                });
            }
            LRESULT(0)
        }
        _ => unsafe { DefWindowProcW(hwnd, msg, wparam, lparam) },
    }
}

fn present_layered(hwnd: HWND, width: i32, height: i32, pixels: &[u32]) {
    unsafe {
        let mem_dc = CreateCompatibleDC(None);
        let bmi = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: width,
                biHeight: -height, // top-down DIB
                biPlanes: 1,
                biBitCount: 32,
                biCompression: BI_RGB.0,
                ..Default::default()
            },
            ..Default::default()
        };
        let mut bits: *mut std::ffi::c_void = std::ptr::null_mut();
        let Ok(dib) = CreateDIBSection(Some(mem_dc), &bmi, DIB_RGB_COLORS, &mut bits, None, 0) else {
            let _ = DeleteDC(mem_dc);
            return;
        };
        if !bits.is_null() {
            std::ptr::copy_nonoverlapping(pixels.as_ptr(), bits as *mut u32, pixels.len());
        }
        let old = SelectObject(mem_dc, dib.into());
        let pt_src = POINT { x: 0, y: 0 };
        let pt_dst = POINT { x: 0, y: 0 };
        let size = SIZE { cx: width, cy: height };
        let blend = BLENDFUNCTION { BlendOp: AC_SRC_OVER as u8, BlendFlags: 0, SourceConstantAlpha: 255, AlphaFormat: AC_SRC_ALPHA as u8 };
        let _ = UpdateLayeredWindow(hwnd, None, Some(&pt_dst), Some(&size), Some(mem_dc), Some(&pt_src), COLORREF(0), Some(&blend), ULW_ALPHA);
        SelectObject(mem_dc, old);
        let _ = DeleteObject(dib.into());
        let _ = DeleteDC(mem_dc);
    }
}

pub fn run(
    interactive: bool,
    commands: Receiver<OverlayCommand>,
    events: Sender<OverlayEventKind>,
    ready: Sender<Result<String, String>>,
) {
    unsafe {
        let Ok(module) = GetModuleHandleW(None) else {
            let _ = ready.send(Err("Não foi possível inicializar a janela de marcação no Windows.".into()));
            return;
        };
        let class_name: Vec<u16> = "StudyHelperOverlayWindow\0".encode_utf16().collect();
        let wc = WNDCLASSW {
            lpfnWndProc: Some(wnd_proc),
            hInstance: HINSTANCE(module.0),
            lpszClassName: PCWSTR(class_name.as_ptr()),
            ..Default::default()
        };
        RegisterClassW(&wc);

        let width = GetSystemMetrics(SM_CXSCREEN).max(640);
        let height = GetSystemMetrics(SM_CYSCREEN).max(480);
        let mut ex_style = WS_EX_LAYERED | WS_EX_TOPMOST | WS_EX_TOOLWINDOW;
        if !interactive {
            ex_style |= WS_EX_TRANSPARENT;
        }
        let Ok(hwnd) = CreateWindowExW(
            ex_style,
            PCWSTR(class_name.as_ptr()),
            PCWSTR::null(),
            WS_POPUP,
            0,
            0,
            width,
            height,
            None,
            None,
            Some(HINSTANCE(module.0)),
            None,
        ) else {
            let _ = ready.send(Err("Falha ao criar a janela transparente de marcação no Windows.".into()));
            return;
        };

        // Exclude this overlay window from screen recording & screen sharing natively!
        let _ = SetWindowDisplayAffinity(hwnd, WDA_EXCLUDEFROMCAPTURE);
        let _ = ShowWindow(hwnd, SW_SHOWNOACTIVATE);

        let state = OverlayState::new(width as u32, height as u32, interactive);
        let initial_state = state.state_event(BACKEND);
        let mut pixels = vec![0u32; (width * height) as usize];
        render_overlay(&state, &mut pixels);
        present_layered(hwnd, width, height, &pixels);

        CTX.with(|cell| {
            *cell.borrow_mut() = Some(WinOverlayContext { state, events: events.clone(), dirty: false, hwnd });
        });

        let _ = ready.send(Ok(BACKEND.into()));
        let _ = events.send(initial_state);

        let mut msg = MSG::default();
        loop {
            while let Ok(cmd) = commands.try_recv() {
                let mut should_close = false;
                CTX.with(|cell| {
                    if let Some(ctx) = cell.borrow_mut().as_mut() {
                        match cmd {
                            OverlayCommand::SetInteractive(on) => {
                                ctx.state.interactive = on;
                                ctx.state.rebuild_layout();
                                update_click_through(hwnd, on);
                                ctx.dirty = true;
                                let _ = ctx.events.send(ctx.state.state_event(BACKEND));
                            }
                            OverlayCommand::Clear => {
                                ctx.state.clear();
                                ctx.dirty = true;
                                let _ = ctx.events.send(ctx.state.state_event(BACKEND));
                            }
                            OverlayCommand::SetClip(active) => {
                                ctx.state.clip_active = active;
                                ctx.state.rebuild_layout();
                                ctx.dirty = true;
                                let _ = ctx.events.send(ctx.state.state_event(BACKEND));
                            }
                            OverlayCommand::Close => {
                                ctx.state.visible = false;
                                let _ = ctx.events.send(ctx.state.state_event(BACKEND));
                                should_close = true;
                            }
                        }
                    }
                });
                if should_close {
                    let _ = DestroyWindow(hwnd);
                    CTX.with(|cell| *cell.borrow_mut() = None);
                    return;
                }
            }

            while PeekMessageW(&mut msg, None, 0, 0, PM_REMOVE).as_bool() {
                let _ = TranslateMessage(&msg);
                DispatchMessageW(&msg);
            }

            let mut keep_going = true;
            let mut needs_paint = false;
            CTX.with(|cell| {
                if let Some(ctx) = cell.borrow_mut().as_mut() {
                    if !ctx.state.visible {
                        keep_going = false;
                    } else if ctx.dirty {
                        render_overlay(&ctx.state, &mut pixels);
                        ctx.dirty = false;
                        needs_paint = true;
                    }
                }
            });

            if !keep_going {
                let _ = DestroyWindow(hwnd);
                CTX.with(|cell| *cell.borrow_mut() = None);
                return;
            }
            if needs_paint {
                present_layered(hwnd, width, height, &pixels);
            }
            std::thread::sleep(std::time::Duration::from_millis(12));
        }
    }
}
