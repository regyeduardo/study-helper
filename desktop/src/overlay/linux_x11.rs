//! Native Linux X11 transparent, always-on-top, click-through overlay using `x11rb` + XShape.

use std::sync::mpsc::{Receiver, Sender};
use std::time::Duration;

use x11rb::connection::Connection;
use x11rb::protocol::shape::{self, ConnectionExt as ShapeExt};
use x11rb::protocol::xproto::{
    ColormapAlloc, ConnectionExt, CreateGCAux, CreateWindowAux, EventMask, ImageFormat, KeyButMask, Rectangle, VisualClass, WindowClass,
};
use x11rb::protocol::Event;
use x11rb::rust_connection::RustConnection;

use crate::overlay::render::render_overlay;
use crate::overlay::{OverlayCommand, OverlayState};
use crate::protocol::OverlayEventKind;

const BACKEND: &str = "linux-x11";

fn find_argb_visual(screen: &x11rb::protocol::xproto::Screen) -> Option<(u8, u32)> {
    for depth in &screen.allowed_depths {
        if depth.depth == 32 {
            for vis in &depth.visuals {
                if vis.class == VisualClass::TRUE_COLOR {
                    return Some((32, vis.visual_id));
                }
            }
        }
    }
    None
}

fn apply_input_shape(conn: &RustConnection, win: u32, state: &OverlayState) {
    let rects = if state.interactive {
        vec![Rectangle { x: 0, y: 0, width: state.width as u16, height: state.height as u16 }]
    } else {
        let (bx, by, bw, bh) = state.toolbar_bounds;
        vec![Rectangle { x: bx.max(0) as i16, y: by.max(0) as i16, width: bw.max(1) as u16, height: bh.max(1) as u16 }]
    };
    let _ = conn.shape_rectangles(shape::SO::SET, shape::SK::INPUT, x11rb::protocol::xproto::ClipOrdering::UNSORTED, win, 0, 0, &rects);
}

fn blit_argb(conn: &RustConnection, win: u32, gc: u32, depth: u8, width: u32, height: u32, pixels: &[u32]) {
    // X11 PutImage has a max request size; upload in horizontal strips to stay well below 256 KB per packet.
    let bytes: &[u8] = unsafe { std::slice::from_raw_parts(pixels.as_ptr() as *const u8, pixels.len() * 4) };
    let stride = (width * 4) as usize;
    let strip_rows = (160_000 / stride.max(1)).max(1) as u32;
    let mut y = 0u32;
    while y < height {
        let rows = strip_rows.min(height - y);
        let start = y as usize * stride;
        let end = (y + rows) as usize * stride;
        let _ = conn.put_image(ImageFormat::Z_PIXMAP, win, gc, width as u16, rows as u16, 0, y as i16, 0, depth, &bytes[start..end]);
        y += rows;
    }
    let _ = conn.flush();
}

/// Basic US/ABNT X11 keycode -> ASCII fallback for hotkeys and quick text labels.
fn x11_keycode_to_char(keycode: u8, shift: bool) -> Option<char> {
    match keycode {
        9 => Some('\u{1b}'),  // Escape
        22 => Some('\u{8}'),  // BackSpace
        36 => Some('\n'),     // Return
        65 => Some(' '),      // Space
        10..=19 => {
            let digits = ['1', '2', '3', '4', '5', '6', '7', '8', '9', '0'];
            Some(digits[(keycode - 10) as usize])
        }
        24 => Some(if shift { 'Q' } else { 'q' }),
        25 => Some(if shift { 'W' } else { 'w' }),
        26 => Some(if shift { 'E' } else { 'e' }),
        27 => Some(if shift { 'R' } else { 'r' }),
        28 => Some(if shift { 'T' } else { 't' }),
        29 => Some(if shift { 'Y' } else { 'y' }),
        30 => Some(if shift { 'U' } else { 'u' }),
        31 => Some(if shift { 'I' } else { 'i' }),
        32 => Some(if shift { 'O' } else { 'o' }),
        33 => Some(if shift { 'P' } else { 'p' }),
        38 => Some(if shift { 'A' } else { 'a' }),
        39 => Some(if shift { 'S' } else { 's' }),
        40 => Some(if shift { 'D' } else { 'd' }),
        41 => Some(if shift { 'F' } else { 'f' }),
        42 => Some(if shift { 'G' } else { 'g' }),
        43 => Some(if shift { 'H' } else { 'h' }),
        44 => Some(if shift { 'J' } else { 'j' }),
        45 => Some(if shift { 'K' } else { 'k' }),
        46 => Some(if shift { 'L' } else { 'l' }),
        52 => Some(if shift { 'Z' } else { 'z' }),
        53 => Some(if shift { 'X' } else { 'x' }),
        54 => Some(if shift { 'C' } else { 'c' }),
        55 => Some(if shift { 'V' } else { 'v' }),
        56 => Some(if shift { 'B' } else { 'b' }),
        57 => Some(if shift { 'N' } else { 'n' }),
        58 => Some(if shift { 'M' } else { 'm' }),
        20 => Some(if shift { '_' } else { '-' }),
        60 => Some('.'),
        _ => None,
    }
}

pub fn run(
    interactive: bool,
    commands: Receiver<OverlayCommand>,
    events: Sender<OverlayEventKind>,
    ready: Sender<Result<String, String>>,
) {
    let Ok((conn, screen_num)) = RustConnection::connect(None) else {
        let _ = ready.send(Err("Não foi possível abrir a conexão gráfica X11 para o overlay.".into()));
        return;
    };
    let screen = &conn.setup().roots[screen_num];
    let width = screen.width_in_pixels as u32;
    let height = screen.height_in_pixels as u32;

    let (depth, visual) = find_argb_visual(screen).unwrap_or((screen.root_depth, screen.root_visual));
    let Ok(colormap) = conn.generate_id() else {
        let _ = ready.send(Err("Falha ao alocar colormap X11.".into()));
        return;
    };
    if conn.create_colormap(ColormapAlloc::NONE, colormap, screen.root, visual).is_err() {
        let _ = ready.send(Err("Falha ao criar colormap transparente X11.".into()));
        return;
    }

    let Ok(win) = conn.generate_id() else {
        let _ = ready.send(Err("Falha ao alocar janela X11.".into()));
        return;
    };
    let mask = EventMask::EXPOSURE
        | EventMask::BUTTON_PRESS
        | EventMask::BUTTON_RELEASE
        | EventMask::POINTER_MOTION
        | EventMask::KEY_PRESS;
    let aux = CreateWindowAux::new()
        .background_pixel(0)
        .border_pixel(0)
        .colormap(colormap)
        .override_redirect(1)
        .event_mask(mask);

    if conn
        .create_window(depth, win, screen.root, 0, 0, width as u16, height as u16, 0, WindowClass::INPUT_OUTPUT, visual, &aux)
        .is_err()
    {
        let _ = ready.send(Err("Falha ao criar janela transparente X11.".into()));
        return;
    }

    let Ok(gc) = conn.generate_id() else {
        let _ = ready.send(Err("Falha ao criar contexto gráfico X11.".into()));
        return;
    };
    let _ = conn.create_gc(gc, win, &CreateGCAux::new());

    let mut state = OverlayState::new(width, height, interactive);
    apply_input_shape(&conn, win, &state);
    let _ = conn.map_window(win);
    let _ = conn.flush();

    let mut pixels = vec![0u32; (width * height) as usize];
    render_overlay(&state, &mut pixels);
    blit_argb(&conn, win, gc, depth, width, height, &pixels);

    let _ = ready.send(Ok(BACKEND.into()));
    let _ = events.send(state.state_event(BACKEND));

    let mut dirty = false;
    loop {
        while let Ok(cmd) = commands.try_recv() {
            match cmd {
                OverlayCommand::SetInteractive(on) => {
                    state.interactive = on;
                    state.rebuild_layout();
                    apply_input_shape(&conn, win, &state);
                    dirty = true;
                    let _ = events.send(state.state_event(BACKEND));
                }
                OverlayCommand::Clear => {
                    state.clear();
                    dirty = true;
                    let _ = events.send(state.state_event(BACKEND));
                }
                OverlayCommand::SetClip(active) => {
                    state.clip_active = active;
                    state.rebuild_layout();
                    apply_input_shape(&conn, win, &state);
                    dirty = true;
                    let _ = events.send(state.state_event(BACKEND));
                }
                OverlayCommand::Close => {
                    state.visible = false;
                    let _ = events.send(state.state_event(BACKEND));
                    let _ = conn.destroy_window(win);
                    let _ = conn.flush();
                    return;
                }
            }
        }

        while let Ok(Some(ev)) = conn.poll_for_event() {
            match ev {
                Event::Expose(_) => dirty = true,
                Event::ButtonPress(b) => {
                    match b.detail {
                        1 => {
                            let emitted = state.on_pointer_down(b.event_x as f32, b.event_y as f32, BACKEND);
                            apply_input_shape(&conn, win, &state);
                            for item in emitted {
                                let _ = events.send(item);
                            }
                            dirty = true;
                        }
                        4 => {
                            state.adjust_size(1);
                            dirty = true;
                        }
                        5 => {
                            state.adjust_size(-1);
                            dirty = true;
                        }
                        _ => {}
                    }
                }
                Event::MotionNotify(m) => {
                    if state.on_pointer_move(m.event_x as f32, m.event_y as f32) {
                        dirty = true;
                    }
                }
                Event::ButtonRelease(b) if b.detail == 1 => {
                    for item in state.on_pointer_up(BACKEND) {
                        let _ = events.send(item);
                    }
                    dirty = true;
                }
                Event::KeyPress(k) => {
                    let shift = k.state.contains(KeyButMask::SHIFT);
                    let ctrl = k.state.contains(KeyButMask::CONTROL);
                    if let Some(ch) = x11_keycode_to_char(k.detail, shift) {
                        for item in state.on_key_char(ch, ctrl, BACKEND) {
                            let _ = events.send(item);
                        }
                        apply_input_shape(&conn, win, &state);
                        dirty = true;
                    }
                }
                _ => {}
            }
        }

        if !state.visible {
            let _ = conn.destroy_window(win);
            let _ = conn.flush();
            return;
        }

        if dirty {
            render_overlay(&state, &mut pixels);
            blit_argb(&conn, win, gc, depth, width, height, &pixels);
            dirty = false;
        }
        std::thread::sleep(Duration::from_millis(12));
    }
}
