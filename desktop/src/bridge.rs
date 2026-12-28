use serde_json::{Value, json};
use std::{
    io::{BufRead, BufReader, Write},
    process::{Child, Command, Stdio},
    sync::mpsc::{Receiver, SyncSender, sync_channel},
    thread,
};

pub struct Bridge {
    process: Child,
    input: SyncSender<Value>,
    pub events: Receiver<Value>,
}
impl Bridge {
    pub fn start(setup: bool) -> std::io::Result<Self> {
        let exe = std::env::current_exe()?.with_file_name("nyanex");
        let mut process = Command::new(exe)
            .arg("desktop-bridge")
            .args(setup.then_some("--setup"))
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()?;
        let output = process.stdout.take().unwrap();
        let mut pipe = process.stdin.take().unwrap();
        let (input, requests) = sync_channel::<Value>(8);
        thread::spawn(move || {
            for v in requests {
                if writeln!(pipe, "{v}").is_err() {
                    break;
                }
            }
        });
        let (tx, events) = sync_channel(256);
        thread::spawn(move || {
            for line in BufReader::new(output).lines().map_while(Result::ok) {
                let Ok(event) = serde_json::from_str::<Value>(&line) else {
                    break;
                };
                let end = event["kind"] == "closed";
                if tx.send(event).is_err() || end {
                    return;
                }
            }
            let _=tx.send(json!({"kind":"closed","text":"Connection closed. Return to Projects to reconnect."}));
        });
        Ok(Self {
            process,
            input,
            events,
        })
    }
    pub fn send(&mut self, v: Value) -> bool {
        self.input.try_send(v).is_ok()
    }
}
impl Drop for Bridge {
    fn drop(&mut self) {
        let _ = self.process.kill();
        let _ = self.process.wait();
    }
}
