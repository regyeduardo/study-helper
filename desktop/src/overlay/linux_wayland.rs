//! Native Linux Wayland overlay using `zwlr_layer_shell_v1` (Overlay layer + `wl_shm` ARGB32 + `wl_region` click-through).
//! Automatically signals `FallbackToX11` on compositors that do not expose `zwlr_layer_shell_v1` (e.g. GNOME XWayland).

use std::os::fd::AsFd;
use std::sync::mpsc::{Receiver, Sender};
use std::time::Duration;

use wayland_client::protocol::{wl_buffer, wl_compositor, wl_keyboard, wl_pointer, wl_region, wl_registry, wl_seat, wl_shm, wl_shm_pool, wl_surface};
use wayland_client::{Connection, Dispatch, QueueHandle, WEnum};
use wayland_protocols_wlr::layer_shell::v1::client::{zwlr_layer_shell_v1, zwlr_layer_surface_v1};

use crate::overlay::render::render_overlay;
use crate::overlay::{OverlayCommand, OverlayState};
use crate::protocol::OverlayEventKind;

const BACKEND: &str = "wayland-layer-shell";

pub enum WaylandFallback {
    FallbackToX11,
    StartedAndDone,
    Fatal(String),
}

struct WlState {
    compositor: Option<wl_compositor::WlCompositor>,
    shm: Option<wl_shm::WlShm>,
    layer_shell: Option<zwlr_layer_shell_v1::ZwlrLayerShellV1>,
    seat: Option<wl_seat::WlSeat>,
    surface: Option<wl_surface::WlSurface>,
    layer_surface: Option<zwlr_layer_surface_v1::ZwlrLayerSurfaceV1>,
    configured: bool,
    width: u32,
    height: u32,
    pointer_x: f32,
    pointer_y: f32,
    ctrl: bool,
    shift: bool,
    dirty: bool,
    closed: bool,
    overlay: OverlayState,
    events: Sender<OverlayEventKind>,
}

impl WlState {
    fn update_input_region(&self, qh: &QueueHandle<Self>) {
        let (Some(comp), Some(surface)) = (&self.compositor, &self.surface) else { return };
        let region: wl_region::WlRegion = comp.create_region(qh, ());
        if self.overlay.interactive {
            region.add(0, 0, self.overlay.width as i32, self.overlay.height as i32);
        } else {
            let (bx, by, bw, bh) = self.overlay.toolbar_bounds;
            region.add(bx.max(0), by.max(0), bw.max(1), bh.max(1));
        }
        surface.set_input_region(Some(&region));
        region.destroy();
    }
}

impl Dispatch<wl_registry::WlRegistry, ()> for WlState {
    fn event(state: &mut Self, registry: &wl_registry::WlRegistry, event: wl_registry::Event, _: &(), _: &Connection, qh: &QueueHandle<Self>) {
        if let wl_registry::Event::Global { name, interface, version } = event {
            match interface.as_str() {
                "wl_compositor" => state.compositor = Some(registry.bind(name, version.min(4), qh, ())),
                "wl_shm" => state.shm = Some(registry.bind(name, 1, qh, ())),
                "zwlr_layer_shell_v1" => state.layer_shell = Some(registry.bind(name, version.min(4), qh, ())),
                "wl_seat" => {
                    let seat: wl_seat::WlSeat = registry.bind(name, version.min(5), qh, ());
                    seat.get_pointer(qh, ());
                    seat.get_keyboard(qh, ());
                    state.seat = Some(seat);
                }
                _ => {}
            }
        }
    }
}

impl Dispatch<wl_compositor::WlCompositor, ()> for WlState {
    fn event(_: &mut Self, _: &wl_compositor::WlCompositor, _: wl_compositor::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_shm::WlShm, ()> for WlState {
    fn event(_: &mut Self, _: &wl_shm::WlShm, _: wl_shm::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_shm_pool::WlShmPool, ()> for WlState {
    fn event(_: &mut Self, _: &wl_shm_pool::WlShmPool, _: wl_shm_pool::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_buffer::WlBuffer, ()> for WlState {
    fn event(_: &mut Self, _: &wl_buffer::WlBuffer, _: wl_buffer::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_surface::WlSurface, ()> for WlState {
    fn event(_: &mut Self, _: &wl_surface::WlSurface, _: wl_surface::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_region::WlRegion, ()> for WlState {
    fn event(_: &mut Self, _: &wl_region::WlRegion, _: wl_region::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<wl_seat::WlSeat, ()> for WlState {
    fn event(_: &mut Self, _: &wl_seat::WlSeat, _: wl_seat::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}
impl Dispatch<zwlr_layer_shell_v1::ZwlrLayerShellV1, ()> for WlState {
    fn event(_: &mut Self, _: &zwlr_layer_shell_v1::ZwlrLayerShellV1, _: zwlr_layer_shell_v1::Event, _: &(), _: &Connection, _: &QueueHandle<Self>) {}
}

impl Dispatch<zwlr_layer_surface_v1::ZwlrLayerSurfaceV1, ()> for WlState {
    fn event(state: &mut Self, layer_surface: &zwlr_layer_surface_v1::ZwlrLayerSurfaceV1, event: zwlr_layer_surface_v1::Event, _: &(), _: &Connection, qh: &QueueHandle<Self>) {
        match event {
            zwlr_layer_surface_v1::Event::Configure { serial, width, height } => {
                layer_surface.ack_configure(serial);
                if width > 0 && height > 0 {
                    state.width = width;
                    state.height = height;
                    state.overlay.width = width;
                    state.overlay.height = height;
                    state.overlay.rebuild_layout();
                }
                state.configured = true;
                state.update_input_region(qh);
                state.dirty = true;
            }
            zwlr_layer_surface_v1::Event::Closed => state.closed = true,
            _ => {}
        }
    }
}

impl Dispatch<wl_pointer::WlPointer, ()> for WlState {
    fn event(state: &mut Self, _: &wl_pointer::WlPointer, event: wl_pointer::Event, _: &(), _: &Connection, qh: &QueueHandle<Self>) {
        match event {
            wl_pointer::Event::Motion { surface_x, surface_y, .. } => {
                state.pointer_x = surface_x as f32;
                state.pointer_y = surface_y as f32;
                if state.overlay.on_pointer_move(state.pointer_x, state.pointer_y) {
                    state.dirty = true;
                }
            }
            wl_pointer::Event::Button { button, state: btn_state, .. } if button == 272 => {
                // BTN_LEFT = 0x110 (272)
                match btn_state {
                    WEnum::Value(wl_pointer::ButtonState::Pressed) => {
                        let evs = state.overlay.on_pointer_down(state.pointer_x, state.pointer_y, BACKEND);
                        state.update_input_region(qh);
                        for ev in evs {
                            let _ = state.events.send(ev);
                        }
                        state.dirty = true;
                    }
                    WEnum::Value(wl_pointer::ButtonState::Released) => {
                        for ev in state.overlay.on_pointer_up(BACKEND) {
                            let _ = state.events.send(ev);
                        }
                        state.dirty = true;
                    }
                    _ => {}
                }
            }
            wl_pointer::Event::Axis { value, .. } => {
                state.overlay.adjust_size(if value < 0.0 { 1 } else { -1 });
                state.dirty = true;
            }
            _ => {}
        }
    }
}

/// Linux evdev keycode -> ASCII for Wayland wl_keyboard events.
fn evdev_to_char(code: u32, shift: bool) -> Option<char> {
    match code {
        1 => Some('\u{1b}'),
        14 => Some('\u{8}'),
        28 => Some('\n'),
        57 => Some(' '),
        2..=11 => Some(['1', '2', '3', '4', '5', '6', '7', '8', '9', '0'][(code - 2) as usize]),
        16 => Some(if shift { 'Q' } else { 'q' }),
        17 => Some(if shift { 'W' } else { 'w' }),
        18 => Some(if shift { 'E' } else { 'e' }),
        19 => Some(if shift { 'R' } else { 'r' }),
        20 => Some(if shift { 'T' } else { 't' }),
        21 => Some(if shift { 'Y' } else { 'y' }),
        22 => Some(if shift { 'U' } else { 'u' }),
        23 => Some(if shift { 'I' } else { 'i' }),
        24 => Some(if shift { 'O' } else { 'o' }),
        25 => Some(if shift { 'P' } else { 'p' }),
        30 => Some(if shift { 'A' } else { 'a' }),
        31 => Some(if shift { 'S' } else { 's' }),
        32 => Some(if shift { 'D' } else { 'd' }),
        33 => Some(if shift { 'F' } else { 'f' }),
        34 => Some(if shift { 'G' } else { 'g' }),
        35 => Some(if shift { 'H' } else { 'h' }),
        36 => Some(if shift { 'J' } else { 'j' }),
        37 => Some(if shift { 'K' } else { 'k' }),
        38 => Some(if shift { 'L' } else { 'l' }),
        44 => Some(if shift { 'Z' } else { 'z' }),
        45 => Some(if shift { 'X' } else { 'x' }),
        46 => Some(if shift { 'C' } else { 'c' }),
        47 => Some(if shift { 'V' } else { 'v' }),
        48 => Some(if shift { 'B' } else { 'b' }),
        49 => Some(if shift { 'N' } else { 'n' }),
        50 => Some(if shift { 'M' } else { 'm' }),
        12 => Some(if shift { '_' } else { '-' }),
        52 => Some('.'),
        _ => None,
    }
}

impl Dispatch<wl_keyboard::WlKeyboard, ()> for WlState {
    fn event(state: &mut Self, _: &wl_keyboard::WlKeyboard, event: wl_keyboard::Event, _: &(), _: &Connection, qh: &QueueHandle<Self>) {
        match event {
            wl_keyboard::Event::Modifiers { mods_depressed, .. } => {
                state.shift = (mods_depressed & 1) != 0;
                state.ctrl = (mods_depressed & 4) != 0;
            }
            wl_keyboard::Event::Key { key, state: WEnum::Value(wl_keyboard::KeyState::Pressed), .. } => {
                if let Some(ch) = evdev_to_char(key, state.shift) {
                    for ev in state.overlay.on_key_char(ch, state.ctrl, BACKEND) {
                        let _ = state.events.send(ev);
                    }
                    state.update_input_region(qh);
                    state.dirty = true;
                }
            }
            _ => {}
        }
    }
}

fn create_shm_file(size: usize) -> Option<std::fs::File> {
    use std::os::fd::FromRawFd;
    let name = std::ffi::CString::new("study-helper-overlay").ok()?;
    let fd = unsafe { libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC) };
    if fd < 0 {
        return None;
    }
    let file = unsafe { std::fs::File::from_raw_fd(fd) };
    file.set_len(size as u64).ok()?;
    Some(file)
}

pub fn try_open(interactive: bool, commands: &Receiver<OverlayCommand>, events: &Sender<OverlayEventKind>) -> Result<(), WaylandFallback> {
    let Ok(conn) = Connection::connect_to_env() else {
        return Err(WaylandFallback::FallbackToX11);
    };
    let mut queue = conn.new_event_queue::<WlState>();
    let qh = queue.handle();
    let display = conn.display();
    let _registry = display.get_registry(&qh, ());

    let mut state = WlState {
        compositor: None,
        shm: None,
        layer_shell: None,
        seat: None,
        surface: None,
        layer_surface: None,
        configured: false,
        width: 1920,
        height: 1080,
        pointer_x: 0.0,
        pointer_y: 0.0,
        ctrl: false,
        shift: false,
        dirty: true,
        closed: false,
        overlay: OverlayState::new(1920, 1080, interactive),
        events: events.clone(),
    };

    if queue.roundtrip(&mut state).is_err() {
        return Err(WaylandFallback::FallbackToX11);
    }
    let (Some(comp), Some(shm), Some(layer_shell)) = (state.compositor.clone(), state.shm.clone(), state.layer_shell.clone()) else {
        return Err(WaylandFallback::FallbackToX11);
    };

    let surface = comp.create_surface(&qh, ());
    let layer_surface = layer_shell.get_layer_surface(&surface, None, zwlr_layer_shell_v1::Layer::Overlay, "study-helper-overlay".into(), &qh, ());
    layer_surface.set_anchor(
        zwlr_layer_surface_v1::Anchor::Top
            | zwlr_layer_surface_v1::Anchor::Bottom
            | zwlr_layer_surface_v1::Anchor::Left
            | zwlr_layer_surface_v1::Anchor::Right,
    );
    layer_surface.set_exclusive_zone(-1);
    layer_surface.set_keyboard_interactivity(zwlr_layer_surface_v1::KeyboardInteractivity::OnDemand);
    surface.commit();

    state.surface = Some(surface.clone());
    state.layer_surface = Some(layer_surface);

    if queue.roundtrip(&mut state).is_err() || !state.configured {
        return Err(WaylandFallback::FallbackToX11);
    }

    let byte_len = (state.width as usize) * (state.height as usize) * 4;
    let Some(file) = create_shm_file(byte_len) else {
        return Err(WaylandFallback::Fatal("Falha ao alocar memória compartilhada Wayland.".into()));
    };
    let pool = shm.create_pool(file.as_fd(), byte_len as i32, &qh, ());
    let buffer = pool.create_buffer(0, state.width as i32, state.height as i32, (state.width * 4) as i32, wl_shm::Format::Argb8888, &qh, ());

    let ptr = unsafe { libc::mmap(std::ptr::null_mut(), byte_len, libc::PROT_READ | libc::PROT_WRITE, libc::MAP_SHARED, std::os::fd::AsRawFd::as_raw_fd(&file), 0) };
    if ptr == libc::MAP_FAILED {
        return Err(WaylandFallback::Fatal("Falha ao mapear buffer Wayland.".into()));
    }

    let _ = events.send(state.overlay.state_event(BACKEND));

    loop {
        while let Ok(cmd) = commands.try_recv() {
            match cmd {
                OverlayCommand::SetInteractive(on) => {
                    state.overlay.interactive = on;
                    state.overlay.rebuild_layout();
                    state.update_input_region(&qh);
                    state.dirty = true;
                    let _ = events.send(state.overlay.state_event(BACKEND));
                }
                OverlayCommand::Clear => {
                    state.overlay.clear();
                    state.dirty = true;
                    let _ = events.send(state.overlay.state_event(BACKEND));
                }
                OverlayCommand::SetClip(active) => {
                    state.overlay.clip_active = active;
                    state.overlay.rebuild_layout();
                    state.update_input_region(&qh);
                    state.dirty = true;
                    let _ = events.send(state.overlay.state_event(BACKEND));
                }
                OverlayCommand::Close => {
                    state.closed = true;
                }
            }
        }

        let _ = queue.dispatch_pending(&mut state);
        if let Some(guard) = conn.prepare_read() {
            let _ = guard.read();
            let _ = queue.dispatch_pending(&mut state);
        }

        if state.closed || !state.overlay.visible {
            state.overlay.visible = false;
            let _ = events.send(state.overlay.state_event(BACKEND));
            break;
        }

        if state.dirty {
            let pixels = unsafe { std::slice::from_raw_parts_mut(ptr as *mut u32, (state.width * state.height) as usize) };
            render_overlay(&state.overlay, pixels);
            surface.attach(Some(&buffer), 0, 0);
            surface.damage_buffer(0, 0, state.width as i32, state.height as i32);
            surface.commit();
            let _ = conn.flush();
            state.dirty = false;
        }
        std::thread::sleep(Duration::from_millis(12));
    }

    unsafe {
        libc::munmap(ptr, byte_len);
    }
    buffer.destroy();
    pool.destroy();
    Err(WaylandFallback::StartedAndDone)
}
