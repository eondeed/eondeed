//! EonDeed 图形钱包的外壳。
//!
//! 外壳自己不碰密钥，也不懂交易。它只做三件事：
//!
//! 1. 启动随包的钱包后台 `rwa serve --stdio`，并在退出时把它关掉；
//! 2. 把界面的请求一行一条写给后台，把后台的回答和通知转回界面；
//! 3. 替界面弹出选文件的对话框、用系统浏览器打开区块浏览器。
//!
//! 界面（WebView）拿不到别的能力：没有文件系统、没有网络、不能起别的进程。
//! 窗口没有系统标题栏，所以另外准许界面拖动和放大窗口，见 capabilities/default.json。
//! 口令只是从界面经过这里转给后台，这里不保存、不打印。

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::collections::HashMap;
use std::io::{BufRead, BufReader, Write};
use std::process::{Child, ChildStdin, ChildStdout, Command, Stdio};
use std::sync::Mutex;
use std::thread;
use std::time::{Duration, Instant};

use serde_json::{json, Value};
use tauri::{AppHandle, Emitter, Manager, RunEvent, State};
use tauri_plugin_dialog::DialogExt;
use tauri_plugin_opener::OpenerExt;
use tokio::sync::oneshot;

/// 后台对一次请求的回答：成功是结果，失败是 `{code, message, message_en}`。
type Reply = Result<Value, Value>;

/// 发给界面的事件名。载荷是 `{event, data}`，event 是后台通知的方法名。
const EVENT: &str = "wallet-event";

/// 随包的钱包后台的文件名。打包和开发时它都被放在外壳可执行文件的旁边。
const SIDECAR: &str = if cfg!(windows) { "rwa.exe" } else { "rwa" };

#[derive(Default)]
struct Backend {
    /// 后台的标准输入。取走（置空）就等于告诉后台该退出了。
    stdin: Mutex<Option<ChildStdin>>,
    child: Mutex<Option<Child>>,
    /// 还没等到回答的请求。
    pending: Mutex<HashMap<u64, oneshot::Sender<Reply>>>,
    /// 后台没能启动时的原因，原样告诉界面。
    failure: Mutex<Option<Fault>>,
}

/// 外壳自己遇到的错误，中英文各一份，由界面按当前语言挑着显示。
#[derive(Clone)]
struct Fault {
    zh: String,
    en: String,
}

fn fault(zh: impl Into<String>, en: impl Into<String>) -> Fault {
    Fault {
        zh: zh.into(),
        en: en.into(),
    }
}

impl From<Fault> for Value {
    fn from(f: Fault) -> Value {
        json!({ "code": "internal", "message": f.zh, "message_en": f.en })
    }
}

fn backend_gone() -> Fault {
    fault("钱包后台已经退出", "The wallet backend has stopped")
}

impl Backend {
    /// 启动后台，并开一个线程读它的输出。
    fn start(&self, app: &AppHandle) -> Result<(), Fault> {
        let exe = tauri::utils::platform::current_exe().map_err(|e| {
            fault(
                format!("找不到钱包应用自己的位置：{e}"),
                format!("Couldn't locate the wallet app: {e}"),
            )
        })?;
        let path = exe
            .parent()
            .ok_or_else(|| {
                fault(
                    "找不到钱包应用所在的目录",
                    "Couldn't locate the wallet app's folder",
                )
            })?
            .join(SIDECAR);
        let mut command = Command::new(&path);
        command
            // 参数是写死的：界面不能让外壳用别的参数启动后台。
            .args(["serve", "--stdio"])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit());
        // 后台是命令行程序，不加这个标志，Windows 会给它弹一个黑色窗口。
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            const CREATE_NO_WINDOW: u32 = 0x0800_0000;
            command.creation_flags(CREATE_NO_WINDOW);
        }
        let mut child = command.spawn().map_err(|e| {
            fault(
                format!("启动不了钱包后台 {}：{e}", path.display()),
                format!("Couldn't start the wallet backend {}: {e}", path.display()),
            )
        })?;
        let stdout = child.stdout.take().ok_or_else(|| {
            fault(
                "拿不到钱包后台的输出",
                "Couldn't read from the wallet backend",
            )
        })?;
        *self.stdin.lock().unwrap() = child.stdin.take();
        *self.child.lock().unwrap() = Some(child);

        let app = app.clone();
        thread::Builder::new()
            .name("wallet-backend-reader".into())
            .spawn(move || read_loop(app, stdout))
            .map_err(|e| {
                fault(
                    format!("开不了读取线程：{e}"),
                    format!("Couldn't start the reader thread: {e}"),
                )
            })?;
        Ok(())
    }

    fn write_line(&self, line: &str) -> Result<(), Fault> {
        let mut guard = self.stdin.lock().unwrap();
        let stdin = guard.as_mut().ok_or_else(backend_gone)?;
        stdin
            .write_all(line.as_bytes())
            .and_then(|_| stdin.write_all(b"\n"))
            .and_then(|_| stdin.flush())
            .map_err(|e| {
                fault(
                    format!("写不进钱包后台：{e}"),
                    format!("Couldn't write to the wallet backend: {e}"),
                )
            })
    }

    /// 让后台退出：先关掉它的标准输入（它会上锁、收尾、自己退出），
    /// 两秒内没退就强行结束。
    fn stop(&self) {
        self.stdin.lock().unwrap().take();
        let Some(mut child) = self.child.lock().unwrap().take() else {
            return;
        };
        let deadline = Instant::now() + Duration::from_secs(2);
        loop {
            match child.try_wait() {
                Ok(Some(_)) => return,
                Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(40)),
                _ => break,
            }
        }
        let _ = child.kill();
        let _ = child.wait();
    }
}

/// 读后台的输出，一行一条。带 id 的是回答，交给等它的请求；
/// 不带 id 的是通知，转成事件发给界面。
fn read_loop(app: AppHandle, stdout: ChildStdout) {
    let backend = app.state::<Backend>();
    for line in BufReader::new(stdout).lines() {
        let Ok(line) = line else { break };
        let Ok(msg) = serde_json::from_str::<Value>(&line) else {
            continue;
        };
        if let Some(id) = msg.get("id").and_then(Value::as_u64) {
            let reply = match msg.get("error") {
                Some(err) if !err.is_null() => Err(err.clone()),
                _ => Ok(msg.get("result").cloned().unwrap_or(Value::Null)),
            };
            if let Some(tx) = backend.pending.lock().unwrap().remove(&id) {
                let _ = tx.send(reply);
            }
        } else if let Some(method) = msg.get("method").and_then(Value::as_str) {
            let data = msg.get("params").cloned().unwrap_or(Value::Null);
            let _ = app.emit(EVENT, json!({ "event": method, "data": data }));
        }
    }
    // 输出断了：后台退出了。还在等的请求都拿不到回答了。
    backend.stdin.lock().unwrap().take();
    backend.pending.lock().unwrap().clear();
    let _ = app.emit(EVENT, json!({ "event": "backend.exit", "data": null }));
}

/// 界面调用钱包后台的唯一入口。id 由界面定，后台的进度通知里会带着它。
#[tauri::command]
async fn wallet_call(
    backend: State<'_, Backend>,
    id: u64,
    method: String,
    params: Option<Value>,
) -> Result<Value, Value> {
    if let Some(reason) = backend.failure.lock().unwrap().clone() {
        return Err(reason.into());
    }
    let (tx, rx) = oneshot::channel();
    if backend.pending.lock().unwrap().insert(id, tx).is_some() {
        return Err(fault("请求编号重复", "Duplicate request number").into());
    }
    // serde_json 会转义换行，所以一条请求一定只占一行。
    let line = json!({ "id": id, "method": method, "params": params }).to_string();
    if let Err(e) = backend.write_line(&line) {
        backend.pending.lock().unwrap().remove(&id);
        return Err(e.into());
    }
    rx.await.unwrap_or_else(|_| Err(backend_gone().into()))
}

/// 让用户选一个保存位置。取消时返回 null。
#[tauri::command]
async fn pick_save_path(app: AppHandle, default_name: String) -> Option<String> {
    app.dialog()
        .file()
        .set_file_name(default_name)
        .blocking_save_file()
        .and_then(|p| p.into_path().ok())
        .map(|p| p.to_string_lossy().into_owned())
}

/// 让用户选一个已有的文件。取消时返回 null。
#[tauri::command]
async fn pick_open_path(app: AppHandle, title: String) -> Option<String> {
    app.dialog()
        .file()
        .set_title(title)
        .add_filter("JSON", &["json"])
        .blocking_pick_file()
        .and_then(|p| p.into_path().ok())
        .map(|p| p.to_string_lossy().into_owned())
}

/// 让用户选几个文件当附件，什么类型都行。取消时返回空的列表。
/// 只把位置交给界面，内容由钱包后台去读。
#[tauri::command]
async fn pick_open_paths(app: AppHandle, title: String) -> Vec<String> {
    app.dialog()
        .file()
        .set_title(title)
        .blocking_pick_files()
        .unwrap_or_default()
        .into_iter()
        .filter_map(|p| p.into_path().ok())
        .map(|p| p.to_string_lossy().into_owned())
        .collect()
}

/// 让用户选一个文件夹。取消时返回 null。
#[tauri::command]
async fn pick_folder(app: AppHandle, title: String) -> Option<String> {
    app.dialog()
        .file()
        .set_title(title)
        .blocking_pick_folder()
        .and_then(|p| p.into_path().ok())
        .map(|p| p.to_string_lossy().into_owned())
}

/// 用系统浏览器打开一个网址。只认 http 和 https，别的一律不开。
#[tauri::command]
fn open_external(app: AppHandle, url: String) -> Result<(), String> {
    if !(url.starts_with("http://") || url.starts_with("https://")) {
        return Err("只能打开 http 或 https 的网址".into());
    }
    app.opener()
        .open_url(url, None::<&str>)
        .map_err(|e| format!("打不开浏览器：{e}"))
}

fn main() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .manage(Backend::default())
        .invoke_handler(tauri::generate_handler![
            wallet_call,
            pick_save_path,
            pick_open_path,
            pick_open_paths,
            pick_folder,
            open_external
        ])
        .setup(|app| {
            let backend = app.state::<Backend>();
            // 后台起不来也让窗口照常打开：界面会把原因显示出来。
            if let Err(reason) = backend.start(app.handle()) {
                *backend.failure.lock().unwrap() = Some(reason);
            }
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("钱包应用启动失败");

    app.run(|app, event| {
        if let RunEvent::Exit = event {
            app.state::<Backend>().stop();
        }
    });
}
