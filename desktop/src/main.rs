mod bridge;
mod images;
mod view;
use images::{Draft, Preview};
use std::sync::Arc;

use bridge::Bridge;
use gpui_kit::{
    component::{
        Theme, ThemeMode,
        input::{InputEvent, InputState, TextareaState},
    },
    *,
};
use serde::Deserialize;
use serde_json::{Value, json};
use std::{
    collections::{HashMap, HashSet},
    time::{Duration, Instant},
};

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Message {
    role: String,
    text: String,
    output: String,
    images: Vec<String>,
}
#[derive(Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Chat {
    #[serde(rename = "ID")]
    id: String,
    title: String,
    model: String,
    effort: String,
    messages: Option<Vec<Message>>,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Model {
    model: String,
    display_name: String,
    default_reasoning_effort: String,
    is_default: bool,
    supported_reasoning_efforts: Vec<Effort>,
}
#[derive(Deserialize)]
struct Effort {
    #[serde(rename = "reasoningEffort")]
    name: String,
}
#[derive(Default, PartialEq, Eq)]
enum Page {
    #[default]
    Connecting,
    Setup,
    Projects,
    Conversation,
}
#[derive(PartialEq, Eq, Clone, Copy)]
enum Menu {
    Model,
    Effort,
}
struct Edit {
    id: String,
    title: String,
    project: bool,
    deleting: bool,
    waiting: bool,
}
#[derive(Default)]
struct Session {
    controls: bool,
    live: bool,
    edit: Option<Edit>,
    clear_composer: bool,
    drafts: HashMap<String, Draft>,
    supports_images: bool,
    attachments: Vec<Arc<Image>>,
    sending_images: bool,
    thumbnails: HashMap<String, Arc<Image>>,
    preview: Option<Preview>,
    update: Option<u64>,
    managed: bool,
    can_back: bool,
    focus_setup: bool,
    page: Page,
    snapshot: Value,
    fingerprint: String,
    project: String,
    chats: Vec<Chat>,
    chat: Chat,
    models: Vec<Model>,
    model: usize,
    effort: String,
    menu: Option<Menu>,
    expanded: HashSet<usize>,
    active: Option<Instant>,
    activity: String,
    usage: String,
    tokens: Value,
    command: String,
    approval: String,
    error: String,
    closed: bool,
    loading: bool,
}
struct Desktop {
    bridge: Option<Bridge>,
    session: Session,
    inputs: Vec<Entity<InputState>>,
    composer: Entity<TextareaState>,
    scroll: ScrollHandle,
    details: bool,
    sidebar: bool,
    narrow: bool,
    dialog_focus: FocusHandle,
    local: bool,
}
fn string(v: &Value) -> String {
    v.as_str().unwrap_or_default().into()
}
impl Desktop {
    fn new(win: &mut Window, cx: &mut Context<Self>) -> Self {
        let inputs = [
            "Device name",
            "Receiver fingerprint",
            "ZeroTier network ID",
            "Receiver address",
            "Project name",
            "New name",
        ]
        .map(|name| cx.new(|cx| InputState::new(win, cx).placeholder(name)))
        .to_vec();
        let composer = cx.new(|cx| {
            TextareaState::new(win, cx)
                .auto_grow(2, 8)
                .submit_on_enter(true)
                .placeholder("Ask Nyanex to work on your project…")
        });
        cx.subscribe_in(&composer, win, |app, _, event: &InputEvent, w, cx| {
            if matches!(event, InputEvent::PressEnter { shift: false, .. }) {
                app.submit(w, cx)
            }
        })
        .detach();
        for f in &inputs {
            cx.subscribe_in(f, win, |app, _, event: &InputEvent, w, cx| {
                if matches!(event, InputEvent::PressEnter { .. }) {
                    app.submit(w, cx)
                }
            })
            .detach();
        }
        cx.spawn(async move |this, cx| {
            loop {
                cx.background_executor()
                    .timer(Duration::from_millis(40))
                    .await;
                if this
                    .update(cx, |app, cx| {
                        let mut changed = false;
                        for _ in 0..128 {
                            let Some(event) =
                                app.bridge.as_ref().and_then(|b| b.events.try_recv().ok())
                            else {
                                break;
                            };
                            app.receive(event);
                            changed = true
                        }
                        if changed
                            || app
                                .session
                                .active
                                .is_some_and(|start| start.elapsed().as_millis() % 320 < 45)
                        {
                            cx.notify()
                        }
                    })
                    .is_err()
                {
                    break;
                }
            }
        })
        .detach();
        let mut app = Self {
            bridge: None,
            session: Session::default(),
            inputs,
            composer,
            scroll: ScrollHandle::new(),
            details: false,
            sidebar: true,
            narrow: false,
            dialog_focus: cx.focus_handle(),
            local: false,
        };
        app.connect();
        app
    }
    fn connect(&mut self) {
        self.open_bridge(false)
    }
    fn open_bridge(&mut self, setup: bool) {
        self.bridge = None;
        self.session = Session::default();
        match Bridge::start(setup) {
            Ok(b) => self.bridge = Some(b),
            Err(e) => {
                self.session.error = format!("Cannot start nyanex beside this app. {e}");
                self.session.closed = true
            }
        }
    }
    fn send(&mut self, v: Value) {
        if !self.bridge.as_mut().is_some_and(|b| b.send(v)) {
            self.session.edit = None;
            self.session.error = "Receiver unavailable. Reconnect to try again.".into();
            self.session.closed = true;
            self.session.active = None;
        }
    }
    fn choose(&mut self, i: usize) {
        let s = &mut self.session;
        s.model = i;
        s.effort = s.models[i].default_reasoning_effort.clone();
        s.menu = None;
    }
    fn receive(&mut self, v: Value) {
        let pinned = self.scroll.max_offset().y + self.scroll.offset().y < px(55.);
        let s = &mut self.session;
        let text = string(&v["text"]);
        match v["kind"].as_str().unwrap_or_default() {
            "desktopUpdate" => {
                s.update = v["version"].as_u64();
                s.managed = v["managed"] == true;
            }
            "setup" => {
                s.can_back = v["canBack"] == true;
                s.focus_setup = s.page != Page::Setup;
                if s.page == Page::Setup {
                    s.error = if text.is_empty() {
                        "Check your device name, fingerprint and network details.".into()
                    } else {
                        text
                    }
                }
                s.page = Page::Setup
            }
            "status" => {
                if s.page != Page::Conversation {
                    if s.page == Page::Setup {
                        s.error.clear();
                    }
                    s.page = Page::Projects;
                    s.snapshot = v["snapshot"].clone();
                    s.fingerprint = string(&v["fingerprint"])
                }
            }
            "ready" => {
                s.controls = v["controls"] == true;
                s.supports_images = v["images"] == true;
                s.models = serde_json::from_value(v["models"].clone()).unwrap_or_default();
                s.chats = serde_json::from_value(v["chats"].clone()).unwrap_or_default();
                s.loading = false;
                if s.models.is_empty() {
                    s.error = "No supported models available.".into();
                    return;
                }
                let i = s.models.iter().position(|m| m.is_default).unwrap_or(0);
                self.choose(i);
            }
            "editError" => {
                if let Some(edit) = &mut s.edit {
                    edit.waiting = false
                }
                s.error = text;
            }
            "edited" => {
                s.edit = None;
                s.error.clear();
                if v.get("chats").is_some() {
                    s.chats = serde_json::from_value(v["chats"].clone()).unwrap_or_default();
                    let removed = string(&v["removed"]);
                    if !removed.is_empty() {
                        s.drafts.remove(&removed);
                        if s.chat.id == removed {
                            s.chat = Chat::default();
                            s.attachments.clear();
                            s.thumbnails.clear();
                            s.live = false;
                            s.tokens = Value::Null;
                            s.expanded.clear();
                            s.clear_composer = true;
                        }
                    }
                    if let Some(chat) = s.chats.iter().find(|c| c.id == s.chat.id) {
                        s.chat.title = chat.title.clone()
                    }
                }
            }
            "image" => s.receive_image(&v),
            "sendError" => {
                s.sending_images = false;
                s.active = None;
                s.error = text;
            }
            "history" => {
                if s.sending_images {
                    s.sending_images = false;
                    s.attachments.clear();
                    s.clear_composer = true;
                }
                s.live = v["live"] == true;
                if !s.live && s.controls {
                    s.tokens = Value::Null
                }
                s.chat = serde_json::from_value(v["chat"].clone()).unwrap_or_default();
                s.chats = serde_json::from_value(v["chats"].clone()).unwrap_or_default();
                if let Some(i) = s.models.iter().position(|m| m.model == s.chat.model) {
                    s.model = i;
                    s.effort = if s.models[i]
                        .supported_reasoning_efforts
                        .iter()
                        .any(|e| e.name == s.chat.effort)
                    {
                        s.chat.effort.clone()
                    } else {
                        s.models[i].default_reasoning_effort.clone()
                    }
                }
                s.loading = false;
                s.expanded.clear();
                self.scroll.scroll_to_bottom();
            }
            "activity" => s.activity = text,
            "usage" => s.usage = text,
            "tokens" => s.tokens = v["usage"].clone(),
            "message" => {
                let i = v["index"].as_u64().unwrap_or_default() as usize;
                let messages = s.chat.messages.get_or_insert_default();
                if i == messages.len() {
                    messages.push(Message {
                        role: string(&v["role"]),
                        images: serde_json::from_value(v["images"].clone()).unwrap_or_default(),
                        ..Default::default()
                    })
                }
                if let Some(m) = messages.get_mut(i) {
                    if v["replace"] == true {
                        m.text = text
                    } else {
                        m.text.push_str(&text)
                    }
                }
                if pinned {
                    self.scroll.scroll_to_bottom()
                }
            }
            "command" => {
                s.command = text;
                if v["confirm"] == true {
                    s.approval = string(&v["approval"])
                }
                self.scroll.scroll_to_bottom()
            }
            "result" => {
                s.chat.messages.get_or_insert_default().push(Message {
                    role: "command".into(),
                    text: string(&v["command"]),
                    output: text,
                    images: serde_json::from_value(v["images"].clone()).unwrap_or_default(),
                });
                s.command.clear();
                s.approval.clear();
                if pinned {
                    self.scroll.scroll_to_bottom()
                }
            }
            "done" => {
                s.active = None;
                if text == "interrupted" || text.starts_with("timed out") {
                    s.live = false;
                    s.tokens = Value::Null
                }
                if text != "completed" {
                    s.error = format!("Turn {text}.")
                }
            }
            "closed" => {
                s.edit = None;
                s.closed = true;
                s.error = text;
                s.active = None;
                s.approval.clear();
                s.command.clear()
            }
            "error" => s.error = text,
            _ => {}
        }
    }
    fn compact(&mut self, cx: &mut Context<Self>) {
        let s = &mut self.session;
        if !s.live || !s.controls || s.loading || s.active.is_some() || s.closed {
            return;
        }
        s.active = Some(Instant::now());
        s.error.clear();
        s.activity = "Compacting context".into();
        s.menu = None;
        let id = s.chat.id.clone();
        self.send(json!({"kind":"compact","chat":id}));
        cx.notify()
    }
    fn save_edit(&mut self, cx: &mut Context<Self>) {
        let Some(edit) = &mut self.session.edit else {
            return;
        };
        if edit.waiting {
            return;
        }
        let name = if edit.deleting {
            edit.title.clone()
        } else {
            self.inputs[5].read(cx).value().trim().to_string()
        };
        if name.is_empty() {
            self.session.error = "Enter a name.".into();
            cx.notify();
            return;
        }
        edit.waiting = true;
        let kind = match (edit.project, edit.deleting) {
            (true, true) => "deleteProject",
            (true, false) => "renameProject",
            (false, true) => "deleteChat",
            (false, false) => "renameChat",
        };
        let req = if edit.project {
            json!({"kind":kind,"project":edit.id,"text":name})
        } else {
            json!({"kind":kind,"chat":edit.id,"text":name})
        };
        self.send(req);
        cx.notify()
    }
    fn submit(&mut self, win: &mut Window, cx: &mut Context<Self>) {
        if let Some(edit) = &self.session.edit {
            if !edit.deleting {
                self.save_edit(cx)
            }
            return;
        }
        let s = &mut self.session;
        if s.closed || s.loading || s.active.is_some() {
            return;
        }
        s.error.clear();
        let field = |i: usize| self.inputs[i].read(cx).value().trim().to_owned();
        match s.page {
            Page::Setup => {
                let network = if self.local { String::new() } else { field(2) };
                if !self.local && network.is_empty() {
                    s.error = "Enter the ZeroTier network ID.".into();
                    cx.notify();
                    return;
                }
                let req =
                    json!({"Name":field(0),"Pin":field(1),"Network":network,"Address":field(3)});
                self.send(req)
            }
            Page::Projects => {
                let name = field(4);
                if !name.is_empty() {
                    self.send(json!({"kind":"project","text":name}));
                    self.inputs[4].update(cx, |i, cx| i.set_value("", win, cx))
                }
            }
            Page::Conversation => {
                let text = self.composer.read(cx).value().trim().to_owned();
                if (text.is_empty() && s.attachments.is_empty()) || s.models.is_empty() {
                    return;
                }
                if text == "/compact" && s.attachments.is_empty() {
                    if !s.live || !s.controls {
                        s.error =
                            "Send a message to start a live context before compacting.".into();
                        cx.notify();
                        return;
                    }
                    self.composer.update(cx, |i, cx| i.set_value("", win, cx));
                    self.compact(cx);
                    return;
                }
                if s.models[s.model].model != s.chat.model {
                    s.tokens = Value::Null
                }
                if text.len() > 32768 || json!(text).to_string().len() > 60000 {
                    s.error = "Message exceeds the 32 KiB limit.".into();
                    return;
                }
                s.activity = "Thinking".into();
                s.active = Some(Instant::now());
                s.menu = None;
                s.drafts.remove(&s.chat.id);
                let mut req = json!({"kind":"send","text":text,"model":s.models[s.model].model,"effort":s.effort,"chat":s.chat.id});
                if s.attachments.is_empty() {
                    self.composer.update(cx, |i, cx| i.set_value("", win, cx));
                } else {
                    s.sending_images = true;
                    req["images"] = json!(images::encode(&s.attachments));
                }
                self.send(req);
            }
            _ => {}
        }
        cx.notify()
    }
}

fn main() {
    application().with_assets(assets::AllAssets).run(|cx| {
        gpui_kit::init(cx);
        Theme::change(ThemeMode::Dark, None, cx);
        let t = Theme::global_mut(cx);
        t.colors.foreground = rgb(0xcdd6f4).into();
        t.colors.background = rgb(0x1e1e2e).into();
        t.colors.muted_foreground = rgb(0x9399b2).into();
        t.colors.primary = rgb(0xcba6f7).into();
        let base = t.font_size;
        let mut zoom = 10i32;
        cx.intercept_keystrokes(move |event, w, cx| {
            let k = &event.keystroke;
            if !k.modifiers.secondary(cx) || k.modifiers.alt {
                return;
            }
            zoom = match k.key.as_str() {
                "+" | "=" | "plus" | "kp_add" => (zoom + 1).min(16),
                "-" | "minus" | "kp_subtract" => (zoom - 1).max(7),
                "0" => 10,
                _ => return,
            };
            cx.stop_propagation();
            w.prevent_default();
            let size = base * (zoom as f32 / 10.);
            Theme::global_mut(cx).font_size = size;
            w.set_rem_size(size);
            w.refresh();
        })
        .detach();
        cx.on_window_closed(|cx, _| {
            if cx.windows().is_empty() {
                cx.quit()
            }
        })
        .detach();
        let bounds = Bounds::centered(None, size(px(1140.), px(780.)), cx);
        gpui_kit::open_window(
            WindowOptions {
                window_bounds: Some(WindowBounds::Windowed(bounds)),
                window_min_size: Some(size(px(810.), px(500.))),
                ..Default::default()
            },
            cx,
            |window, cx| {
                window.set_window_title("Nyanex");
                cx.new(|cx| Desktop::new(window, cx))
            },
        )
        .expect("open Nyanex");
        cx.activate(true);
    });
}

#[cfg(test)]
mod tests {
    use super::{Chat, Model};
    #[test]
    fn icons_are_embedded() {
        for icon in [
            "cat",
            "panel-right",
            "square-pen",
            "chevron-down",
            "minimize-2",
            "ellipsis",
            "trash",
        ] {
            let asset = gpui_kit::assets::AllAssets::get(&format!("icons/{icon}.svg"))
                .unwrap_or_else(|| panic!("missing icon {icon}"));
            assert!(
                matches!(asset.data, std::borrow::Cow::Borrowed(_)),
                "{icon} was loaded from disk"
            );
        }
    }
    use serde_json::json;

    #[test]
    fn receiver_history_preserves_chat_id_and_command_output() {
        let chat: Chat = serde_json::from_value(json!({
            "ID":"project-chat","Title":"Example",
            "Messages":[{"Role":"command","Text":"pwd","Output":"exit 0\n/work"}]
        }))
        .unwrap();
        assert_eq!(chat.id, "project-chat");
        let messages = chat.messages.unwrap();
        assert_eq!(messages[0].output, "exit 0\n/work");
        let summary: Chat =
            serde_json::from_value(json!({"ID":"example","Messages":null})).unwrap();
        assert!(summary.messages.is_none());
    }

    #[test]
    fn model_picker_uses_receiver_efforts() {
        let model: Model = serde_json::from_value(json!({
            "model":"sample","displayName":"Sample","isDefault":true,
            "supportedReasoningEfforts":[{"reasoningEffort":"medium"}],
            "defaultReasoningEffort":"medium"
        }))
        .unwrap();
        assert_eq!(
            model.supported_reasoning_efforts[0].name,
            model.default_reasoning_effort
        );
    }
}
