use super::*;
use gpui_kit::base::StyledExt;
use gpui_kit::{
    component::{
        input::{Input, Textarea},
        progress::ProgressCircle,
        text::TextView,
        tooltip::Tooltip,
    },
    prelude::FluentBuilder as _,
};

const BASE: u32 = 0x1e1e2e;
const PANEL: u32 = 0x181825;
const SURFACE: u32 = 0x313244;
const LINE: u32 = 0x45475a;
const FG: u32 = 0xcdd6f4;
const SUB: u32 = 0xa6adc8;
const MUTED: u32 = 0x9399b2;
const MAUVE: u32 = 0xcba6f7;
const GREEN: u32 = 0xa6e3a1;
const RED: u32 = 0xf38ba8;
const BLUE: u32 = 0x89b4fa;
fn col() -> Div {
    div().flex().flex_col().min_w_0()
}
fn row() -> Div {
    div().flex().flex_row().items_center().gap_2().min_w_0()
}
fn hint(t: impl Into<SharedString>) -> Div {
    div()
        .text_size(rems(0.75))
        .text_color(rgb(SUB))
        .child(t.into())
}
fn icon(name: &str) -> Svg {
    svg()
        .path(format!("icons/{name}.svg"))
        .size(rems(1.0))
        .text_color(rgb(SUB))
        .flex_shrink_0()
}
fn brand() -> Div {
    row()
        .gap_2()
        .text_color(rgb(MAUVE))
        .font_semibold()
        .text_size(rems(1.1875))
        .child(icon("cat").size(rems(1.5)))
        .child("Nyanex")
}
fn button(id: impl Into<ElementId>, symbol: &str, text: impl Into<SharedString>) -> Stateful<Div> {
    let t = text.into();
    row()
        .id(id)
        .cursor_pointer()
        .flex_shrink_0()
        .rounded_lg()
        .px_3()
        .h(rems(2.125))
        .text_size(rems(0.8125))
        .font_medium()
        .hover(|d| d.bg(rgb(LINE)).text_color(rgb(FG)))
        .when(!symbol.is_empty(), |d| {
            d.child(icon(symbol).text_color(rgb(
                if matches!(symbol, "arrow-up" | "link" | "plus") {
                    PANEL
                } else {
                    SUB
                },
            )))
        })
        .when(!t.is_empty(), |d| d.child(div().truncate().child(t)))
}
fn primary(id: &'static str, symbol: &str, t: &'static str) -> Stateful<Div> {
    button(id, symbol, t).bg(rgb(MAUVE)).text_color(rgb(PANEL))
}
fn copy_button(id: usize, text: String) -> Stateful<Div> {
    button(("copy", id), "copy", "")
        .text_color(rgb(MUTED))
        .on_click(move |_, _, cx| cx.write_to_clipboard(ClipboardItem::new_string(text.clone())))
}
fn mono(text: String) -> Div {
    div()
        .p_3()
        .rounded_lg()
        .bg(rgb(0x11111b))
        .font_family("monospace")
        .text_size(rems(0.8125))
        .text_color(rgb(FG))
        .child(text)
}
fn items(v: &Value) -> &[Value] {
    v.as_array().map(Vec::as_slice).unwrap_or_default()
}
fn duration_text(seconds: u64) -> String {
    if seconds < 60 {
        format!("{seconds}s")
    } else {
        format!("{}m {:02}s", seconds / 60, seconds % 60)
    }
}
fn tokens(n: i64) -> String {
    if n < 1000 {
        return n.to_string();
    }
    let k = n as f64 / 1000.;
    format!("{}k", format!("{k:.1}").trim_end_matches(".0"))
}
fn context_usage(v: &Value) -> Option<(f32, String)> {
    let used = v["Last"]["TotalTokens"].as_i64()?;
    let capacity = v["ModelContextWindow"].as_i64()?;
    if capacity <= 0 || used < 0 {
        return None;
    }
    let pct = 100. * used as f32 / capacity as f32;
    let fraction = if pct > 0. && pct < 1. {
        "<1%".into()
    } else {
        format!("{pct:.0}%")
    };
    Some((
        pct,
        format!(
            "{fraction} used · {}/{} tokens",
            tokens(used),
            tokens(capacity)
        ),
    ))
}
fn activity_line(activity: &str, elapsed: Duration) -> Div {
    let compact = activity == "Compacting context";
    let color = if compact { BLUE } else { MAUVE };
    let wave = row().gap_1().children((0..3).map(move |i| {
        div()
            .rounded_full()
            .size(rems(0.34))
            .bg(rgb(color))
            .with_animation(
                ("pulse", i as usize),
                Animation::new(Duration::from_millis(1250)).repeat(),
                move |d, t| {
                    let phase = (t - i as f32 * 0.14) * std::f32::consts::TAU;
                    d.opacity(0.58 + 0.42 * phase.sin())
                },
            )
    }));
    row()
        .px_2()
        .py_1()
        .gap_3()
        .child(wave)
        .child(
            hint(activity.to_owned())
                .text_color(rgb(color))
                .font_medium(),
        )
        .child(div().flex_1())
        .child(hint(duration_text(elapsed.as_secs())).text_color(rgb(SUB)))
}
impl Desktop {
    fn context_ring(&self, cx: &mut Context<Self>) -> Stateful<Div> {
        let s = &self.session;
        let enabled = s.controls && s.live && s.active.is_none() && !s.loading && !s.closed;
        let (pct, mut label) = context_usage(&s.tokens)
            .unwrap_or((0., "Context usage available after a model request".into()));
        if enabled {
            label.push_str("\nClick to compact context")
        }
        let color = if pct >= 90. {
            RED
        } else if pct >= 75. {
            0xf9e2af
        } else {
            MAUVE
        };
        row()
            .id("context-meter")
            .px_2()
            .h(rems(2.))
            .rounded_lg()
            .tooltip(move |w, cx| Tooltip::new(label.clone()).build(w, cx))
            .child(
                ProgressCircle::new("context-usage")
                    .value(pct)
                    .color(rgb(color))
                    .size(rems(1.2))
                    .accessibility_label("Context usage"),
            )
            .when(enabled, |d| {
                d.cursor_pointer()
                    .hover(|d| d.bg(rgb(SURFACE)))
                    .on_click(cx.listener(|a, _, _, cx| a.compact(cx)))
            })
    }
    fn edit_button(
        i: usize,
        id: String,
        title: String,
        project: bool,
        cx: &mut Context<Self>,
    ) -> Stateful<Div> {
        button(("edit-item", i), "ellipsis", "")
            .px_2()
            .text_color(rgb(MUTED))
            .tooltip(|w, cx| Tooltip::new("Rename or delete").build(w, cx))
            .on_click(cx.listener(move |a, _, w, cx| {
                a.session.menu = None;
                a.session.error.clear();
                a.session.edit = Some(Edit {
                    id: id.clone(),
                    title: title.clone(),
                    project,
                    deleting: false,
                    waiting: false,
                });
                a.inputs[5].update(cx, |i, cx| {
                    i.set_value(title.clone(), w, cx);
                    i.focus(w, cx)
                });
                cx.notify()
            }))
    }
    fn editor(&self, e: &Edit, cx: &mut Context<Self>) -> Div {
        let noun = if e.project { "project" } else { "chat" };
        let mut panel = col()
            .w_full()
            .max_w(rems(30.))
            .p_6()
            .gap_4()
            .rounded_xl()
            .bg(rgb(PANEL));
        if e.deleting {
            let warning = if e.project {
                "Permanently remove this project's VM disk, files, chats and saved context. This cannot be undone."
            } else {
                "Permanently remove this chat and its saved context. Project files will stay intact."
            };
            panel = panel
                .child(
                    div()
                        .text_xl()
                        .font_semibold()
                        .child(format!("Delete {noun}?")),
                )
                .child(e.title.clone())
                .child(hint(warning));
        } else {
            panel = panel
                .child(
                    div()
                        .text_xl()
                        .font_semibold()
                        .child(format!("Rename {noun}")),
                )
                .child(Input::new(&self.inputs[5]));
        }
        if !self.session.error.is_empty() {
            panel = panel.child(hint(self.session.error.clone()).text_color(rgb(RED)))
        }
        let actions = row()
            .when(!e.deleting, |d| {
                d.child(
                    button("remove", "trash", "Delete…")
                        .text_color(rgb(RED))
                        .on_click(cx.listener(|a, _, w, cx| {
                            a.dialog_focus.focus(w, cx);
                            if let Some(e) = a.session.edit.as_mut() {
                                e.deleting = true
                            }
                            a.session.error.clear();
                            cx.notify()
                        })),
                )
            })
            .child(div().flex_1())
            .child(
                button("cancel-edit", "", "Cancel").on_click(cx.listener(|a, _, _, cx| {
                    a.session.edit = None;
                    a.session.error.clear();
                    cx.notify()
                })),
            )
            .child(
                button(
                    "submit-edit",
                    "",
                    if e.deleting { "Delete" } else { "Save" },
                )
                .bg(rgb(if e.deleting { RED } else { MAUVE }))
                .text_color(rgb(PANEL))
                .on_click(cx.listener(|a, _, _, cx| a.save_edit(cx))),
            );
        col()
            .size_full()
            .justify_center()
            .items_center()
            .child(panel.when_else(
                e.waiting,
                |d| d.child(hint("Saving…")),
                |d| d.child(actions),
            ))
    }
}

impl Desktop {
    fn update_button(&self, cx: &mut Context<Self>) -> Option<Stateful<Div>> {
        let s = &self.session;
        let version = s.update?;
        let busy = s.active.is_some() || s.loading;
        let label = if s.managed {
            "Update with Nix"
        } else {
            "Update available"
        };
        let tooltip = if s.managed {
            format!("Update your Nix package to build {version}")
        } else if busy {
            "Finish or stop the current turn before restarting".to_string()
        } else {
            format!("Click to restart and install build {version}")
        };
        Some(
            button("desktop-update", "circle-arrow-up", label)
                .bg(rgb(SURFACE))
                .text_color(rgb(GREEN))
                .tooltip(move |w, cx| Tooltip::new(tooltip.clone()).build(w, cx))
                .when(!busy && !s.managed, |d| {
                    d.on_click(cx.listener(|a, _, _, cx| {
                        if a.session.active.is_some() || a.session.loading {
                            return;
                        }
                        // Leave unsent work intact until the user explicitly clears it.
                        if !a.composer.read(cx).value().trim().is_empty()
                            || !a.session.attachments.is_empty()
                            || a.session
                                .drafts
                                .values()
                                .any(|d| !d.text.trim().is_empty() || !d.images.is_empty())
                            || !a.inputs[4].read(cx).value().trim().is_empty()
                        {
                            a.session.error =
                                "Save or clear unsent drafts before restarting.".into();
                            cx.notify();
                            return;
                        }
                        a.bridge = None;
                        std::process::exit(75)
                    }))
                }),
        )
    }
    fn sidebar(&self, cx: &mut Context<Self>) -> Div {
        let s = &self.session;
        let ready = !s.closed && !s.loading && s.active.is_none();
        col()
            .w(rems(15.125))
            .flex_shrink_0()
            .h_full()
            .bg(rgb(PANEL))
            .p_3()
            .gap_2()
            .child(
                row()
                    .justify_between()
                    .px_2()
                    .h(rems(2.625))
                    .child(brand())
                    .child(
                        button("hide", "panel-left-close", "")
                            .text_color(rgb(SUB))
                            .on_click(cx.listener(|a, _, _, cx| {
                                a.sidebar = false;
                                cx.notify()
                            })),
                    ),
            )
            .child(
                button("projects", "folder-open", "Projects")
                    .text_color(rgb(SUB))
                    .when(s.active.is_some(), |b| b.opacity(0.45))
                    .on_click(cx.listener(|a, _, win, cx| {
                        if a.session.active.is_none() {
                            a.composer.update(cx, |i, cx| i.set_value("", win, cx));
                            a.connect();
                            cx.notify()
                        }
                    })),
            )
            .child(
                button("new", "square-pen", "New chat")
                    .when(!ready, |b| b.opacity(0.45))
                    .bg(rgb(SURFACE))
                    .text_color(rgb(MAUVE))
                    .when(ready, |b| {
                        b.on_click(cx.listener(|a, _, win, cx| a.select("", win, cx)))
                    }),
            )
            .child(hint("CHATS").mt_5().px_3().font_semibold())
            .child(
                col()
                    .id("history")
                    .overflow_y_scroll()
                    .flex_1()
                    .gap_1()
                    .when(s.chats.is_empty(), |d| {
                        d.child(hint("Your project chats appear here.").px_3().py_2())
                    })
                    .children(s.chats.iter().enumerate().map(|(i, c)| {
                        let id = c.id.clone();
                        let choice = button(("chat", i), "message-square", c.title.clone())
                            .min_w_0()
                            .flex_1()
                            .when(s.chat.id == id, |b| {
                                b.bg(rgb(SURFACE)).text_color(rgb(MAUVE))
                            })
                            .when(ready, |b| {
                                b.on_click(cx.listener(move |a, _, win, cx| a.select(&id, win, cx)))
                            });
                        row().w_full().gap_1().flex_shrink_0().child(choice).when(
                            ready && s.controls,
                            |d| {
                                d.child(Self::edit_button(
                                    i,
                                    c.id.clone(),
                                    c.title.clone(),
                                    false,
                                    cx,
                                ))
                            },
                        )
                    })),
            )
            .children(self.update_button(cx))
            .child(
                row()
                    .border_t_1()
                    .border_color(rgb(SURFACE))
                    .pt_3()
                    .p_2()
                    .child(div().rounded_full().size(rems(0.5)).bg(rgb(if s.closed {
                        RED
                    } else {
                        GREEN
                    })))
                    .child(hint(if s.closed {
                        "Disconnected"
                    } else {
                        "Paired receiver"
                    })),
            )
    }
    fn select(&mut self, id: &str, win: &mut Window, cx: &mut Context<Self>) {
        if self.narrow {
            self.sidebar = false;
        }
        if !id.is_empty() && id == self.session.chat.id {
            self.composer.update(cx, |i, cx| i.focus(win, cx));
            cx.notify();
            return;
        }
        self.session.drafts.insert(
            self.session.chat.id.clone(),
            Draft {
                text: self.composer.read(cx).value().to_string(),
                images: std::mem::take(&mut self.session.attachments),
            },
        );
        let draft = self.session.drafts.remove(id).unwrap_or_default();
        self.session.attachments = draft.images;
        self.session.thumbnails.clear();
        self.session.loading = true;
        self.session.error.clear();
        self.session.tokens = Value::Null;
        self.session.menu = None;
        self.send(json!({"kind":"select","chat":id}));
        self.composer.update(cx, |i, cx| {
            i.set_value(draft.text, win, cx);
            i.focus(win, cx)
        });
        cx.notify()
    }
    fn landing(&self, cx: &mut Context<Self>) -> Div {
        let s = &self.session;
        let mut content = col()
            .w_full()
            .max_w(rems(30.625))
            .gap_3()
            .p_6()
            .child(brand().mb_4());
        if !s.error.is_empty() {
            content = content.child(hint(s.error.clone()).text_color(rgb(RED)))
        }
        if s.closed {
            content = content
                .child(
                    button("edit", "settings", "Change receiver").on_click(cx.listener(
                        |a, _, _, cx| {
                            a.open_bridge(true);
                            cx.notify()
                        },
                    )),
                )
                .child(
                    primary("retry", "refresh-cw", "Reconnect").on_click(cx.listener(
                        |a, _, _, cx| {
                            a.connect();
                            cx.notify()
                        },
                    )),
                )
        } else if s.page == Page::Setup {
            if s.can_back {
                content = content.child(
                    button("back-to-receiver", "arrow-left", "Back")
                        .text_color(rgb(SUB))
                        .on_click(cx.listener(|a, _, _, cx| {
                            a.connect();
                            cx.notify()
                        })),
                );
            }
            let modes = ["ZeroTier", "This computer"]
                .into_iter()
                .enumerate()
                .map(|(i, label)| {
                    button(("mode", i), "", label)
                        .when(self.local == (i == 1), |d| {
                            d.bg(rgb(SURFACE)).text_color(rgb(MAUVE))
                        })
                        .on_click(cx.listener(move |a, _, _, cx| {
                            a.local = i == 1;
                            cx.notify()
                        }))
                });
            let fields = if self.local { 2 } else { 4 };
            let guidance = "Copy the fingerprint from Setup on the receiver. Pairing saves this receiver as your current profile.";
            content = content
                .child(div().text_2xl().font_semibold().child("Pair a receiver"))
                .child(hint(guidance))
                .child(row().children(modes))
                .children(self.inputs[..fields].iter().map(Input::new))
                .child(
                    primary("pair", "link", "Pair device")
                        .on_click(cx.listener(|a, _, w, cx| a.submit(w, cx))),
                );
        } else if s.page == Page::Projects {
            content = content.children(self.update_button(cx));
            if s.snapshot["Device"]["State"] != "approved" {
                content = content
                    .child(div().text_xl().child("Waiting for device approval"))
                    .child(hint("Compare this fingerprint on the receiver."))
                    .child(mono(s.fingerprint.clone()))
                    .child(copy_button(0, s.fingerprint.clone()))
            } else {
                content = content
                    .child(
                        row()
                            .justify_between()
                            .child(div().text_2xl().font_semibold().child("Projects"))
                            .child(button("change", "settings", "Change receiver").on_click(
                                cx.listener(|a, _, _, cx| {
                                    a.open_bridge(true);
                                    cx.notify()
                                }),
                            )),
                    )
                    .child(hint("Open an approved project or request a new one."))
                    .child(
                        row()
                            .child(div().flex_1().child(Input::new(&self.inputs[4])))
                            .child(
                                primary("request", "plus", "Request")
                                    .on_click(cx.listener(|a, _, w, cx| a.submit(w, cx))),
                            ),
                    )
                    .when(s.snapshot["SetupNeeded"] == true, |d| {
                        d.child(
                            hint(
                                "Chat is available. Set up the VM on the receiver to run commands.",
                            )
                            .text_color(rgb(0xf9e2af)),
                        )
                    })
                    .children(
                        items(&s.snapshot["Projects"])
                            .iter()
                            .enumerate()
                            .filter(|(_, p)| p["State"] != "revoked")
                            .map(|(i, p)| {
                                let name = string(&p["Name"]);
                                let id = string(&p["ID"]);
                                let choice = button(("project", i), "folder", name.clone())
                                    .min_w_0()
                                    .flex_1()
                                    .bg(rgb(SURFACE))
                                    .h(rems(2.875))
                                    .child(div().flex_1())
                                    .when_else(
                                        p["State"] == "approved",
                                        |d| {
                                            d.child(icon("chevron-right")).on_click(cx.listener(
                                                move |a, _, w, cx| {
                                                    a.session.page = Page::Conversation;
                                                    a.session.project = name.clone();
                                                    a.session.loading = true;
                                                    a.session.error.clear();
                                                    a.session.activity = "Connecting".into();
                                                    a.send(json!({"kind":"open","text":id}));
                                                    a.composer.update(cx, |i, cx| i.focus(w, cx));
                                                    cx.notify()
                                                },
                                            ))
                                        },
                                        |d| d.child(hint("Awaiting approval")),
                                    );
                                row().gap_1().w_full().flex_shrink_0().child(choice).when(
                                    s.snapshot["ProjectEditing"] == true && p["Busy"] != true,
                                    |d| {
                                        d.child(Self::edit_button(
                                            i,
                                            string(&p["ID"]),
                                            string(&p["Name"]),
                                            true,
                                            cx,
                                        ))
                                    },
                                )
                            }),
                    )
            }
        } else {
            content = content.child(hint("Connecting to receiver…"))
        }
        col().size_full().items_center().child(
            col()
                .id("landing")
                .w_full()
                .h_full()
                .overflow_y_scroll()
                .items_center()
                .child(content.my_auto()),
        )
    }
    fn close_preview(&mut self, win: &mut Window, cx: &mut Context<Self>) {
        self.session.preview = None;
        self.composer.update(cx, |i, cx| i.focus(win, cx));
        cx.notify();
    }

    fn picture(
        &self,
        id: String,
        image: Arc<Image>,
        draft: bool,
        cx: &mut Context<Self>,
    ) -> Stateful<Div> {
        let size = if draft { (5., 4.) } else { (19., 12.) };
        div()
            .id(SharedString::from(format!("picture-{id}")))
            .cursor_pointer()
            .rounded_lg()
            .overflow_hidden()
            .bg(rgb(PANEL))
            .border_1()
            .border_color(rgb(LINE))
            .hover(|d| d.border_color(rgb(MAUVE)))
            .w(rems(size.0))
            .max_w_full()
            .h(rems(size.1))
            .relative()
            .child(
                img(image.clone())
                    .absolute()
                    .inset_0()
                    .size_full()
                    .aspect_ratio(size.0 / size.1),
            )
            .on_click(cx.listener(move |a, _, win, cx| {
                a.session.preview = Some(Preview {
                    id: id.clone(),
                    image: image.clone(),
                    loading: !draft,
                });
                a.dialog_focus.focus(win, cx);
                if !draft {
                    a.send(json!({"kind":"image","chat":a.session.chat.id,"text":id}));
                }
                cx.notify()
            }))
    }

    fn message(&self, i: usize, m: &Message, cx: &mut Context<Self>) -> Div {
        let wrap = col().w_full().max_w(rems(48.75)).flex_shrink_0();
        let body = match m.role.as_str() {
            "image" => wrap.child(hint(m.text.clone())),
            "compact" => wrap.items_center().child(
                row()
                    .child(icon("minimize-2"))
                    .child(hint("Context compacted")),
            ),
            "user" => wrap.items_end().when(!m.text.is_empty(), |wrap| {
                wrap.child(
                    div()
                        .max_w(relative(0.85))
                        .rounded_xl()
                        .px_4()
                        .py_3()
                        .bg(rgb(SURFACE))
                        .child(m.text.clone()),
                )
            }),
            "summary" | "command" => {
                let open = self.session.expanded.contains(&i);
                let command = m.role == "command";
                let label = if command {
                    format!("$  {}", m.text.lines().next().unwrap_or(""))
                } else {
                    "Reasoning summary".into()
                };
                wrap.gap_1()
                    .child(
                        row()
                            .child(
                                button(
                                    ("expand", i),
                                    if open {
                                        "chevron-down"
                                    } else {
                                        "chevron-right"
                                    },
                                    label,
                                )
                                .flex_1()
                                .text_color(rgb(if command && !m.output.starts_with("exit 0") {
                                    RED
                                } else {
                                    SUB
                                }))
                                .on_click(cx.listener(
                                    move |a, _, _, cx| {
                                        if !a.session.expanded.remove(&i) {
                                            a.session.expanded.insert(i);
                                        }
                                        cx.notify()
                                    },
                                )),
                            )
                            .child(copy_button(i, m.text.clone())),
                    )
                    .when(open, |d| {
                        d.child(mono(if command {
                            format!("$ {}\n\n{}", m.text, m.output)
                        } else {
                            m.text.clone()
                        }))
                    })
            }
            _ => wrap
                .gap_1()
                .child(
                    row()
                        .text_color(rgb(MAUVE))
                        .child(icon("cat"))
                        .child(hint("Nyanex").font_semibold())
                        .child(div().flex_1())
                        .child(copy_button(i, m.text.clone())),
                )
                .child(
                    TextView::markdown(("markdown", i), m.text.clone())
                        .selectable(true)
                        .image_source(|_| "icons/image.svg".into())
                        .on_link_click(|_, _, _, _| {}),
                ),
        };
        body.when(!m.images.is_empty(), |body| {
            body.gap_2().child(
                row()
                    .w_full()
                    .flex_wrap()
                    .when(m.role == "user", |d| d.justify_end())
                    .children(m.images.iter().map(|id| {
                        if let Some(image) = self.session.thumbnails.get(id) {
                            self.picture(id.clone(), image.clone(), false, cx)
                                .into_any_element()
                        } else {
                            hint("Image preview").h(rems(12.)).into_any_element()
                        }
                    })),
            )
        })
    }
    fn composer(&self, short: bool, cx: &mut Context<Self>) -> Div {
        let s = &self.session;
        let mut bar = row().gap_1().flex_wrap();
        if let Some(model) = s.models.get(s.model) {
            for (kind, id, symbol, label) in [
                (Menu::Model, "models", "box", model.display_name.clone()),
                (
                    Menu::Effort,
                    "effort",
                    "sliders-horizontal",
                    s.effort.clone(),
                ),
            ] {
                bar = bar.child(
                    button(id, symbol, label)
                        .text_color(rgb(SUB))
                        .child(icon("chevron-down").size(rems(0.75)))
                        .when(s.active.is_none(), |b| {
                            b.on_click(cx.listener(move |a, _, _, cx| {
                                let m = &mut a.session.menu;
                                *m = if *m == Some(kind) { None } else { Some(kind) };
                                cx.notify()
                            }))
                        }),
                )
            }
        }
        bar = bar.child(div().flex_1()).child(self.context_ring(cx));
        if s.active.is_some() {
            bar = bar.child(
                button("stop", "square", "Stop")
                    .text_color(rgb(RED))
                    .on_click(cx.listener(|a, _, _, cx| {
                        a.send(json!({"kind":"stop"}));
                        cx.notify()
                    })),
            )
        } else {
            bar = bar.child(
                primary("send", "arrow-up", "Send")
                    .when(s.loading || s.closed, |b| b.opacity(0.4))
                    .on_click(cx.listener(|a, _, w, cx| a.submit(w, cx))),
            )
        }
        let mut area = col()
            .w_full()
            .max_w(rems(48.75))
            .flex_shrink_0()
            .gap_2()
            .pb_3();
        if !s.error.is_empty() {
            area = area.child(
                row()
                    .child(hint(s.error.clone()).text_color(rgb(RED)).flex_1())
                    .when(s.closed, |d| {
                        d.child(
                            button("back", "refresh-cw", "Projects").on_click(cx.listener(
                                |a, _, w, cx| {
                                    a.composer.update(cx, |i, cx| i.set_value("", w, cx));
                                    a.connect();
                                    cx.notify()
                                },
                            )),
                        )
                    }),
            )
        }
        if let Some(menu) = s.menu {
            let options: Vec<_> = match menu {
                Menu::Model => s.models.iter().map(|m| m.display_name.clone()).collect(),
                Menu::Effort => s.models[s.model]
                    .supported_reasoning_efforts
                    .iter()
                    .map(|e| e.name.clone())
                    .collect(),
            };
            area = area.child(
                col()
                    .id("options")
                    .overflow_y_scroll()
                    .max_h(rems(if short { 5.5 } else { 12.8125 }))
                    .w(rems(17.5))
                    .bg(rgb(PANEL))
                    .rounded_lg()
                    .p_2()
                    .children(options.into_iter().enumerate().map(|(i, label)| {
                        let selected = match menu {
                            Menu::Model => i == s.model,
                            Menu::Effort => label == s.effort,
                        };
                        button(
                            ("option", i),
                            if selected { "check" } else { "" },
                            label.clone(),
                        )
                        .when(selected, |d| d.text_color(rgb(MAUVE)))
                        .on_click(cx.listener(move |a, _, _, cx| {
                            match menu {
                                Menu::Model => a.choose(i),
                                Menu::Effort => {
                                    a.session.effort = label.clone();
                                    a.session.menu = None
                                }
                            }
                            cx.notify()
                        }))
                    })),
            )
        }
        if !s.command.is_empty() {
            let decisions = ["Allow once", "Allow this session", "Decline"]
                .into_iter()
                .enumerate()
                .map(|(i, label)| {
                    button(("approval", i), "", label)
                        .bg(rgb(SURFACE))
                        .text_color(rgb(if i == 2 { RED } else { GREEN }))
                        .on_click(cx.listener(move |a, _, _, cx| {
                            let approval = std::mem::take(&mut a.session.approval);
                            let kind = if i == 2 { "decline" } else { "approve" };
                            let scope = if i == 1 { "session" } else { "" };
                            a.send(json!({"kind":kind,"approval":approval,"text":scope}));
                            cx.notify()
                        }))
                });
            let command = div()
                .id("command")
                .max_h(rems(if short { 3. } else { 8.75 }))
                .overflow_y_scroll()
                .child(mono(s.command.clone()));
            area = area.child(
                col()
                    .gap_2()
                    .child(hint("Project VM    /work"))
                    .child(command)
                    .when(!s.approval.is_empty(), |d| {
                        d.child(row().flex_wrap().children(decisions))
                    }),
            );
        }
        if let Some(start) = s.active {
            area = area.child(activity_line(&s.activity, start.elapsed()));
        } else if s.loading {
            area = area.child(hint(s.activity.clone()))
        }
        let app = cx.weak_entity();
        let textarea = Textarea::new(&self.composer)
            .readonly(s.sending_images)
            .on_paste(move |item, _, cx| {
                app.update(cx, |a, cx| {
                    let consumed = a.session.paste_images(item);
                    if consumed {
                        cx.notify()
                    }
                    consumed
                })
                .unwrap_or(false)
            })
            .appearance(false)
            .bordered(false);
        let box_area = col()
            .border_1()
            .border_color(rgb(LINE))
            .rounded_xl()
            .bg(rgb(0x252537))
            .p_3()
            .gap_2()
            .when(!s.attachments.is_empty(), |d| {
                d.child(self.draft_images(cx))
            })
            .child(textarea)
            .child(bar);
        area.child(box_area).when(!short, |d| {
            let label = if s.supports_images {
                "Enter to send    ·    Shift + Enter for a new line    ·    Ctrl + V to paste an image"
            } else {
                "Enter to send    ·    Shift + Enter for a new line"
            };
            d.child(hint(label).text_center())
        })
    }

    fn draft_images(&self, cx: &mut Context<Self>) -> Div {
        let pictures = self
            .session
            .attachments
            .iter()
            .enumerate()
            .map(|(i, image)| {
                let remove = div()
                    .id(("remove", i))
                    .absolute()
                    .top_0()
                    .right_0()
                    .p_1()
                    .occlude()
                    .cursor_pointer()
                    .rounded_full()
                    .bg(rgb(SURFACE))
                    .hover(|d| d.bg(rgb(LINE)))
                    .child(icon("x"))
                    .tooltip(|w, cx| Tooltip::new("Remove image").build(w, cx))
                    .on_click(cx.listener(move |a, _, win, cx| {
                        cx.stop_propagation();
                        if !a.session.sending_images && i < a.session.attachments.len() {
                            a.session.attachments.remove(i);
                            a.session.error.clear();
                            a.composer.update(cx, |i, cx| i.focus(win, cx));
                            cx.notify()
                        }
                    }));
                div()
                    .relative()
                    .child(self.picture(format!("draft-{i}"), image.clone(), true, cx))
                    .when(!self.session.sending_images, |d| d.child(remove))
            });
        row().flex_wrap().children(pictures)
    }
    fn details(&self) -> Div {
        let s = &self.session;
        let last = &s.tokens["Last"];
        col()
            .w(rems(14.25))
            .flex_shrink_0()
            .h_full()
            .bg(rgb(PANEL))
            .gap_3()
            .p_5()
            .child(row().child(icon("activity")).child("Session"))
            .child(hint("RECEIVER").mt_4())
            .child(s.activity.clone())
            .child(hint("PROJECT VM").mt_4())
            .child(hint(if s.usage.is_empty() {
                "Idle".into()
            } else {
                s.usage.clone()
            }))
            .child(hint("LAST MODEL REQUEST").mt_4())
            .children(
                [
                    ("Input", "InputTokens"),
                    ("Cached", "CachedInputTokens"),
                    ("Output", "OutputTokens"),
                    ("Reasoning", "ReasoningOutputTokens"),
                ]
                .map(|(label, k)| {
                    row().justify_between().child(hint(label)).child(
                        hint(
                            last[k]
                                .as_i64()
                                .map(|v| v.to_string())
                                .unwrap_or_else(|| "—".into()),
                        )
                        .text_color(rgb(BLUE)),
                    )
                }),
            )
            .child(hint("CONTEXT WINDOW").mt_4())
            .child(hint(
                s.tokens["ModelContextWindow"]
                    .as_i64()
                    .map(|v| format!("{v} tokens"))
                    .unwrap_or_else(|| "—".into()),
            ))
    }
}
impl Render for Desktop {
    fn render(&mut self, win: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        if std::mem::take(&mut self.session.clear_composer) {
            let composer = self.composer.clone();
            win.on_next_frame(move |w, cx| {
                composer.update(cx, |i, cx| {
                    i.set_value("", w, cx);
                    i.focus(w, cx)
                })
            });
        }
        if std::mem::take(&mut self.session.focus_setup) {
            let first = self.inputs[0].clone();
            win.on_next_frame(move |win, cx| first.update(cx, |i, cx| i.focus(win, cx)));
        }
        let s = &self.session;
        let root = row()
            .size_full()
            .gap_0()
            .bg(rgb(BASE))
            .text_color(rgb(FG))
            .text_size(rems(0.9375))
            .capture_action(
                cx.listener(|a, _: &gpui_kit::component::input::Escape, _, cx| {
                    if a.session.edit.as_ref().is_some_and(|e| !e.waiting) {
                        a.session.edit = None;
                        a.session.error.clear();
                        cx.stop_propagation();
                        cx.notify()
                    } else if a.session.page == Page::Setup && a.session.can_back {
                        cx.stop_propagation();
                        a.connect();
                        cx.notify()
                    }
                }),
            )
            .capture_key_down(cx.listener(|a, e: &KeyDownEvent, win, cx| {
                if e.keystroke.key == "escape" {
                    if a.session.preview.is_some() {
                        a.close_preview(win, cx);
                        cx.stop_propagation();
                        return;
                    }
                    if a.session.edit.as_ref().is_some_and(|e| !e.waiting) {
                        a.session.edit = None;
                        a.session.error.clear();
                        cx.stop_propagation();
                        cx.notify()
                    } else if a.session.page == Page::Setup && a.session.can_back {
                        a.connect();
                    }
                    a.session.menu = None;
                    cx.notify()
                }
            }));
        if let Some(preview) = &s.preview {
            let image = preview.image.clone();
            return root.track_focus(&self.dialog_focus).child(
                col()
                    .size_full()
                    .p_4()
                    .gap_3()
                    .child(
                        row()
                            .child(hint(if preview.loading {
                                "Loading original…"
                            } else {
                                "Image preview"
                            }))
                            .child(div().flex_1())
                            .when(
                                !preview.loading
                                    && !preview.id.starts_with("draft-")
                                    && !s.sending_images
                                    && !s.closed,
                                |d| {
                                    d.child(
                                        button("attach-image", "image", "Attach to message")
                                            .on_click(cx.listener(move |a, _, win, cx| {
                                                a.session.paste_images(&ClipboardItem::new_image(
                                                    &image,
                                                ));
                                                a.close_preview(win, cx);
                                            })),
                                    )
                                },
                            )
                            .child(
                                button("close-preview", "x", "Close").on_click(
                                    cx.listener(|a, _, win, cx| a.close_preview(win, cx)),
                                ),
                            ),
                    )
                    .child(img(preview.image.clone()).w_full().flex_1().min_h_0()),
            );
        }
        if let Some(e) = &s.edit {
            return root
                .track_focus(&self.dialog_focus)
                .child(self.editor(e, cx));
        }
        if s.page != Page::Conversation {
            return root.child(self.landing(cx));
        }
        let narrow = win.viewport_size().width < win.rem_size() * 47.;
        if self.narrow != narrow {
            self.narrow = narrow;
            self.sidebar = !narrow;
        }
        let sidebar = self.sidebar;
        let short = win.viewport_size().height < win.rem_size() * 30.;
        let messages = s.chat.messages.as_deref().unwrap_or_default();
        let header =
            row()
                .w_full()
                .flex_shrink_0()
                .h(rems(3.5))
                .px_4()
                .border_b_1()
                .border_color(rgb(SURFACE))
                .when(!sidebar, |d| {
                    d.child(button("show", "panel-left", "").on_click(cx.listener(
                        |a, _, w, cx| {
                            a.sidebar = true;
                            if w.viewport_size().width < w.rem_size() * (1050. / 16.) {
                                a.details = false
                            }
                            cx.notify()
                        },
                    )))
                })
                .when(!sidebar, |d| d.children(self.update_button(cx)))
                .child(hint(s.project.clone()).max_w(relative(0.4)).truncate())
                .child(icon("chevron-right").text_color(rgb(MUTED)))
                .child(div().flex_1().font_semibold().truncate().child(
                    if s.chat.title.is_empty() {
                        "New chat".into()
                    } else {
                        s.chat.title.clone()
                    },
                ))
                .when(
                    win.viewport_size().width >= win.rem_size() * (805. / 16.),
                    |d| {
                        d.child(
                            button("details", "panel-right", "")
                                .when(self.details, |d| d.text_color(rgb(MAUVE)))
                                .on_click(cx.listener(|a, _, w, cx| {
                                    a.details = !a.details;
                                    if a.details
                                        && a.sidebar
                                        && w.viewport_size().width < w.rem_size() * (1050. / 16.)
                                    {
                                        a.sidebar = false
                                    }
                                    cx.notify()
                                })),
                        )
                    },
                );
        let thread = col()
            .id("thread")
            .flex_1()
            .min_h_0()
            .w_full()
            .items_center()
            .overflow_y_scroll()
            .track_scroll(&self.scroll)
            .py_6()
            .gap_4()
            .when(messages.is_empty() && !short, |d| {
                d.justify_center()
                    .child(icon("cat").size(rems(2.875)).text_color(rgb(MAUVE)))
                    .child(
                        div()
                            .text_2xl()
                            .font_semibold()
                            .child("What should we build?"),
                    )
                    .child(hint(format!("Working in {}", s.project)))
            })
            .children(
                messages
                    .iter()
                    .enumerate()
                    .map(|(i, m)| self.message(i, m, cx)),
            );
        if narrow && sidebar {
            return root.child(self.sidebar(cx).w_full());
        }
        root.when(sidebar, |d| d.child(self.sidebar(cx)))
            .child(
                col().flex_1().h_full().child(header).child(
                    col()
                        .flex_1()
                        .min_h_0()
                        .items_center()
                        .px_5()
                        .child(thread)
                        .child(
                            col()
                                .id("composer-panel")
                                .w_full()
                                .items_center()
                                .max_h(relative(0.94))
                                .overflow_y_scroll()
                                .flex_shrink_0()
                                .child(self.composer(short, cx)),
                        ),
                ),
            )
            .when(
                self.details
                    && win.viewport_size().width
                        >= win.rem_size() * (if sidebar { 1050. } else { 805. } / 16.),
                |d| d.child(self.details()),
            )
    }
}

#[cfg(test)]
mod tests {
    use super::{Value, context_usage, duration_text, json};
    #[test]
    fn context_meter_uses_current_window() {
        let usage = json!({"Last":{"TotalTokens":160000},"Total":{"TotalTokens":900000},"ModelContextWindow":258400});
        assert_eq!(
            context_usage(&usage).unwrap().1,
            "62% used · 160k/258.4k tokens"
        );
        assert!(context_usage(&Value::Null).is_none());
        assert!(
            context_usage(&json!({"Last":{"TotalTokens":42},"ModelContextWindow":0})).is_none()
        );
    }
    #[test]
    fn elapsed_time_switches_at_one_minute() {
        assert_eq!(duration_text(59), "59s");
        assert_eq!(duration_text(60), "1m 00s");
        assert_eq!(duration_text(124), "2m 04s");
    }
}
