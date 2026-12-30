//! `obp node` against a real, private tmux server (skipped when tmux is absent).

use serde_json::{json, Value};
use std::io::Write;
use std::os::unix::fs::PermissionsExt;
use std::os::unix::process::CommandExt;
use std::path::PathBuf;
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Mutex;
use std::time::{Duration, Instant};

/// A private tmux server addressed only by an explicit socket path (`-S`), which tmux never
/// resolves elsewhere. The user's own server is never reachable from here.
struct Tmux {
    dir: PathBuf,
    socket: PathBuf,
}

static NEXT: AtomicUsize = AtomicUsize::new(0);

/// macOS can't open a pipe that no other thread's child inherits. A tmux server
/// started by such a child would hold a helper's stdin open until it ends.
static FORK: Mutex<()> = Mutex::new(());

impl Tmux {
    fn new() -> Option<Tmux> {
        Command::new("tmux").arg("-V").output().ok()?;
        let n = NEXT.fetch_add(1, Ordering::SeqCst);
        let dir = PathBuf::from("/tmp").join(format!("obp-t{}-{n}", std::process::id()));
        std::fs::create_dir_all(&dir).ok()?;
        let t = Tmux { socket: dir.join("s"), dir };
        t.tmux(&["-f", "/dev/null", "start-server", ";", "set-option", "-s", "exit-empty", "off"]);
        Some(t)
    }

    /// `obp node <verb>`, about to run, with the test's own tmux first on PATH.
    fn helper(&self, verb: &str) -> Command {
        let path = std::env::var("PATH").unwrap();
        let mut c = Command::new(env!("CARGO_BIN_EXE_obp"));
        c.args(["node", verb])
            .env("OBP_TMUX_SOCKET", &self.socket)
            .env("XDG_STATE_HOME", &self.dir)
            .env("PATH", format!("{}:{path}", self.dir.join("bin").display()))
            .stdin(Stdio::piped())
            .stdout(Stdio::piped());
        c
    }

    /// Run tmux itself on the private server.
    fn tmux(&self, args: &[&str]) -> String {
        let out = Command::new("tmux").arg("-S").arg(&self.socket).args(args).output().unwrap();
        String::from_utf8_lossy(&out.stdout).trim().to_string()
    }

    /// The uid of every pane, "-" for one without.
    fn tags(&self) -> Vec<String> {
        let tags = self.tmux(&["list-panes", "-a", "-F", "#{?@obp_uid,#{@obp_uid},-}"]);
        tags.lines().map(String::from).collect()
    }

    /// Each tagged pane: its id, its uid and the script of its agent.
    fn agents(&self) -> Vec<String> {
        let all = self.tmux(&["list-panes", "-a", "-F", "#{pane_id} #{@obp_uid} #{pane_start_command}"]);
        all.lines()
            .filter(|l| l.split(' ').nth(1).is_some_and(|uid| !uid.is_empty()))
            .map(|l| l.replace("sh -c ", "").replace('"', ""))
            .collect()
    }

    /// What `agents` says when only `uid` runs, on the pane that was opened.
    fn started(&self, uid: &str, seconds: u32) -> Vec<String> {
        let all = self.tmux(&["list-panes", "-a", "-F", "#{pane_id} #{pane_start_command}"]);
        let end = format!("sh -c \"exec sleep {seconds}\"");
        let pane = all.lines().find_map(|l| l.strip_suffix(&end)).unwrap_or_default();
        vec![format!("{pane}{uid} exec sleep {seconds}")]
    }

    fn node(&self, verb: &str, req: Value) -> (bool, Value) {
        let mut child = {
            let _one_at_a_time = FORK.lock().unwrap();
            self.helper(verb).spawn().unwrap()
        };
        child.stdin.take().unwrap().write_all(req.to_string().as_bytes()).unwrap();
        let out = child.wait_with_output().unwrap();
        (out.status.success(), serde_json::from_slice(&out.stdout).expect("stdout is one JSON value"))
    }
}

impl Drop for Tmux {
    fn drop(&mut self) {
        if self.socket.starts_with(&self.dir) && self.socket.exists() {
            let _ = Command::new("tmux").arg("-S").arg(&self.socket).arg("kill-server").output();
        }
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

fn agent(uid: &str, script: &str) -> Value {
    json!({
        "uid": uid, "session": "demo", "name": format!("agent-{uid}"), "cwd": "/",
        "argv": ["sh", "-c", script], "env": {"OBP_POD_UID": uid}
    })
}

#[test]
fn pod_lifecycle_verbs_drive_a_real_tmux_server() {
    let Some(t) = Tmux::new() else { return };

    assert_eq!(t.node("version", json!({})), (true, json!({"contract": "v0"})));

    let menu = r#"printf 'Bash(rm -rf build)\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n'; echo "uid=$OBP_POD_UID"; sleep 30"#;
    let (ok, r) = t.node("spawn", agent("u1", menu));
    assert!(ok, "{r}");
    let pane = r["pane"].as_str().unwrap().to_string();
    assert!(pane.starts_with('%'));
    assert_eq!(t.node("spawn", agent("u1", menu)).1["pane"], pane, "spawn is idempotent per uid");

    let (ok, second) = t.node("spawn", agent("u2", "sleep 30"));
    assert!(ok, "second agent joins the existing session: {second}");
    assert_ne!(second["pane"], pane);

    let deadline = Instant::now() + Duration::from_secs(5);
    let st = loop {
        let (_, st) = t.node("state", json!({"uid": "u1"}));
        if st["state"] == "approve" || Instant::now() > deadline {
            break st;
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    assert_eq!(
        st,
        json!({"pane": pane, "state": "approve", "question": "Do you want to proceed?",
               "tool_use_id": "", "source": "screen"})
    );

    let (_, panes) = t.node("list-panes", json!({}));
    let uids: Vec<&str> = panes.as_array().unwrap().iter().map(|p| p["uid"].as_str().unwrap()).collect();
    assert_eq!(uids, ["u1", "u2"]);

    assert_eq!(t.node("kill", json!({"uid": "u1"})), (true, json!({"killed": true})));
    assert_eq!(t.node("kill", json!({"uid": "u1"})), (true, json!({"killed": false})));

    let (ok, err) = t.node("state", json!({"uid": "u1"}));
    assert!(!ok && err["error"].as_str().unwrap().contains("no pane for uid u1"));
    let (ok, err) = t.node("spawn", json!({"uid": "u9"}));
    assert!(!ok && err["error"].as_str().unwrap().contains("parsing request"));
}

fn eventually(what: &str, mut done: impl FnMut() -> bool) {
    let deadline = Instant::now() + Duration::from_secs(5);
    while !done() {
        assert!(Instant::now() < deadline, "{what}");
        std::thread::sleep(Duration::from_millis(20));
    }
}

fn on_path(program: &str) -> PathBuf {
    let path = std::env::var_os("PATH").unwrap();
    std::env::split_paths(&path).map(|d| d.join(program)).find(|p| p.exists()).unwrap()
}

/// A helper killed between two tmux calls, as when `obp-kube down` stops the
/// node: a pane left without its uid would be started a second time.
#[test]
fn a_spawn_cut_short_leaves_no_untagged_pane() {
    let Some(t) = Tmux::new() else { return };
    let bin = t.dir.join("bin");
    std::fs::create_dir_all(&bin).unwrap();
    let real = on_path("tmux");
    let real = real.display();
    let kills_its_caller = format!(
        "#!/bin/sh\n{real} \"$@\"; code=$?\n\
         [ -z \"$({real} -S \"$OBP_TMUX_SOCKET\" list-panes -a 2>/dev/null)\" ] || kill -9 $PPID\n\
         exit $code\n"
    );
    std::fs::write(bin.join("tmux"), kills_its_caller).unwrap();
    std::fs::set_permissions(bin.join("tmux"), std::fs::Permissions::from_mode(0o755)).unwrap();

    let mut child = t.helper("spawn").spawn().unwrap();
    child.stdin.take().unwrap().write_all(agent("k1", "sleep 30").to_string().as_bytes()).unwrap();
    assert!(!child.wait().unwrap().success(), "the helper was killed");
    assert_eq!(t.tags(), ["k1"]);
}

/// The user's own hooks run between opening a pane and tagging it.
#[test]
fn a_hook_that_splits_the_window_does_not_take_the_tag() {
    let Some(t) = Tmux::new() else { return };
    t.tmux(&["new-session", "-d", "-s", "demo", "--", "sleep", "30"]);
    for (i, split) in ["split-window -v", "split-window -b", "split-window -d", "new-window"].iter().enumerate() {
        t.tmux(&["set-hook", "-g", "after-new-window", &format!("{split} 'exec sleep 31'")]);
        t.tmux(&["set-hook", "-g", "after-new-session", &format!("{split} 'exec sleep 31'")]);
        for session in ["demo", &format!("new{i}")] {
            let uid = format!("{session}-{i}");
            let mut req = agent(&uid, "exec sleep 30");
            req["session"] = json!(session);
            let (ok, r) = t.node("spawn", req);
            assert!(ok, "{split} in {session}: {r}");
            assert_eq!(t.agents(), t.started(&uid, 30), "{split} in {session}");
            assert_eq!(t.node("kill", json!({"uid": uid})), (true, json!({"killed": true})));
            assert_eq!(t.agents(), [""; 0], "{split} in {session}");
        }
    }
}

#[test]
fn agents_started_together_keep_their_own_tags_whatever_a_hook_does() {
    let Some(t) = Tmux::new() else { return };
    t.tmux(&["new-session", "-d", "-s", "demo", "--", "sleep", "30"]);
    for (round, hook) in ["run-shell true", "run-shell 'sleep 0.2'", "split-window -v ; run-shell true"].iter().enumerate() {
        t.tmux(&["set-hook", "-g", "after-new-window", hook]);
        let reqs: Vec<Value> = (0..6).map(|i| agent(&format!("w{round}{i}"), &format!("exec sleep 4{i}"))).collect();
        let panes: Vec<Value> = spawn_together(&t, &reqs)
            .into_iter()
            .map(|(ok, r)| {
                assert!(ok, "{hook}: {r}");
                r["pane"].clone()
            })
            .collect();
        let tagged = t.agents();
        for (i, pane) in panes.iter().enumerate() {
            let own = format!("{} w{round}{i} exec sleep 4{i}", pane.as_str().unwrap());
            assert!(tagged.contains(&own), "{hook}: {own} not in {tagged:#?}");
            t.node("kill", json!({"uid": format!("w{round}{i}")}));
        }
        assert_eq!(tagged.len(), 6, "{hook}: {tagged:#?}");
    }
}

/// tmux would keep it as `team\\api`, and never find `team\api` again.
#[test]
fn a_session_name_tmux_rewrites_opens_nothing() {
    let Some(t) = Tmux::new() else { return };
    t.tmux(&["new-session", "-d", "-s", "demo", "--", "sleep", "30"]);
    let mut req = agent("n1", "sleep 30");
    req["session"] = json!("team\\api");
    for _ in 0..2 {
        let (ok, r) = t.node("spawn", req.clone());
        assert!(!ok && r["error"].as_str().unwrap().contains("can't address a session"), "{r}");
    }
    assert_eq!(t.tags(), ["-"], "no agent runs unseen");
    req["session"] = json!("team/api");
    assert!(t.node("spawn", req).0);
    assert_eq!(t.tags(), ["-", "n1"]);
}

/// Your own `after-new-window` hook can keep tmux busy between the two commands.
#[test]
fn a_killed_helper_still_gets_its_pane_tagged() {
    let Some(t) = Tmux::new() else { return };
    t.tmux(&["new-session", "-d", "-s", "demo", "--", "sleep", "30"]);
    t.tmux(&["set-hook", "-g", "after-new-window", "run-shell 'sleep 1'"]);

    let mut child = t.helper("spawn").process_group(0).spawn().unwrap();
    child.stdin.take().unwrap().write_all(agent("h1", "sleep 30").to_string().as_bytes()).unwrap();
    eventually("the window opened", || t.tags().len() == 2);
    Command::new("kill").args(["-9", "--", &format!("-{}", child.id())]).status().unwrap();
    child.wait().unwrap();
    eventually("the pane was tagged", || t.tags() == ["-", "h1"]);
}

/// Spawn every request at once, as Virtual Kubelet does.
fn spawn_together(t: &Tmux, reqs: &[Value]) -> Vec<(bool, Value)> {
    std::thread::scope(|s| {
        let all: Vec<_> = reqs.iter().map(|r| s.spawn(|| t.node("spawn", r.clone()))).collect();
        all.into_iter().map(|h| h.join().unwrap()).collect()
    })
}

#[test]
fn agents_started_together_share_their_new_session() {
    let Some(t) = Tmux::new() else { return };
    for round in 0..8 {
        let mut reqs: Vec<Value> =
            (0..8).map(|i| agent(&format!("r{round}-{i}"), "sleep 30")).collect();
        reqs.iter_mut().for_each(|r| r["session"] = json!(format!("team/{round}")));
        for (ok, r) in spawn_together(&t, &reqs) {
            assert!(ok, "round {round}: {r}");
        }
    }
    let mut tags = t.tags();
    tags.sort();
    let want: Vec<String> = (0..8).flat_map(|r| (0..8).map(move |i| format!("r{r}-{i}"))).collect();
    assert_eq!(tags, want);
}

/// An agent that ends at once takes its session with it.
#[test]
fn a_session_that_just_closed_is_opened_again() {
    let Some(t) = Tmux::new() else { return };
    assert!(t.node("spawn", json!({"uid": "keep", "session": "other", "name": "n", "cwd": "/",
        "argv": ["sleep", "30"]})).0);
    for round in 0..8 {
        let reqs: Vec<Value> =
            (0..8).map(|i| agent(&format!("e{round}-{i}"), "exit 0")).collect();
        for (ok, r) in spawn_together(&t, &reqs) {
            assert!(ok, "round {round}: {r}");
        }
    }
}

#[test]
fn one_uid_asked_for_together_is_one_agent() {
    let Some(t) = Tmux::new() else { return };
    let reqs = vec![agent("same", "sleep 30"); 8];
    let panes: Vec<Value> = spawn_together(&t, &reqs).into_iter().map(|(_, r)| r["pane"].clone()).collect();
    assert!(panes[0].is_string() && panes.iter().all(|p| *p == panes[0]), "{panes:?}");
    assert_eq!(t.tags(), ["same"]);
}

/// A busy server refuses a client just as a missing one does.
#[test]
fn a_server_that_does_not_answer_is_an_error_and_not_replaced() {
    let Some(t) = Tmux::new() else { return };
    t.tmux(&["kill-server"]);
    eventually("the server ended", || t.tmux(&["-N", "display-message", "-p", "up"]).is_empty());
    for (verb, req) in [("list-panes", json!({})), ("spawn", agent("z1", "sleep 30"))] {
        let (ok, r) = t.node(verb, req);
        assert!(!ok && r["error"].is_string(), "{verb}: {r}");
    }
    assert_eq!(t.tmux(&["-N", "display-message", "-p", "up"]), "", "nobody started one");
}

#[test]
fn every_word_reaches_the_agent_as_it_is() {
    let Some(t) = Tmux::new() else { return };
    let dir = t.dir.join("a #{b} #[c]");
    std::fs::create_dir_all(&dir).unwrap();
    let words = [
        "two\n   # lines", "'\"\\\"'", "$HOME ~ %1 #{pane_id} ##", "{ a ; b } ;", "❯ é", "",
        "-n", &"long ".repeat(20_000),
    ];
    let mut argv = vec!["sh", "-c", r#"printf '%s\036' "$@" "$E" "$(pwd -P)" >out; mv out done; sleep 30"#, "sh"];
    argv.extend(words);
    let (ok, r) = t.node("spawn", json!({"uid": "w1", "session": "a, {b} c/d", "name": "n",
        "cwd": dir, "argv": argv, "env": {"E": "x;\ty"}}));
    assert!(ok, "{r}");
    eventually("the agent ran", || dir.join("done").exists());
    let got = std::fs::read_to_string(dir.join("done")).unwrap();
    let mut want: Vec<String> = words.iter().map(|w| w.to_string()).collect();
    want.extend(["x;\ty".to_string(), dir.canonicalize().unwrap().display().to_string()]);
    let got: Vec<&str> = got.split_terminator('\u{1e}').collect();
    assert_eq!(got.len(), want.len());
    for (got, want) in got.iter().zip(&want) {
        assert_eq!((got.len(), &got[..got.len().min(80)]), (want.len(), &want[..want.len().min(80)]));
    }
    assert_eq!(t.tmux(&["list-sessions", "-F", "#{session_name}"]), "a, {b} c/d");
    assert!(t.node("spawn", json!({"uid": "w2", "session": "a, {b} c/d", "name": "n", "cwd": "/",
        "argv": ["sleep", "30"]})).0, "the session is found again");
    assert_eq!(t.tags(), ["w1", "w2"]);
}

fn wait_for(t: &Tmux, uid: &str, needle: &str) -> String {
    let deadline = Instant::now() + Duration::from_secs(5);
    loop {
        let (_, r) = t.node("capture", json!({"uid": uid}));
        let text = r["text"].as_str().unwrap_or_default().to_string();
        if text.contains(needle) || Instant::now() > deadline {
            return text;
        }
        std::thread::sleep(Duration::from_millis(100));
    }
}

#[test]
fn action_verbs_answer_menus_only_while_they_show() {
    let Some(t) = Tmux::new() else { return };
    let script = r#"printf 'Do you want to proceed?\n ❯ 1. Yes\n   2. No\n'; read a; clear; echo "got:$a"; read b; echo "said:$b"; sleep 30"#;
    assert!(t.node("spawn", agent("a1", script)).0);
    wait_for(&t, "a1", "Do you want to proceed?");

    assert_eq!(t.node("approve", json!({"uid": "a1", "choice": 2})), (true, json!({"sent": true})));
    assert!(wait_for(&t, "a1", "got:2").contains("got:2"), "the digit reached the agent");
    assert_eq!(
        t.node("approve", json!({"uid": "a1"})),
        (true, json!({"sent": false})),
        "no menu on screen, so nothing is sent"
    );

    assert_eq!(t.node("send", json!({"uid": "a1", "text": "add a retry"})), (true, json!({"sent": true})));
    assert!(wait_for(&t, "a1", "said:add a retry").contains("said:add a retry"));

    let (ok, err) = t.node("send", json!({"uid": "a1", "text": "two\nlines"}));
    assert!(!ok && err["error"].as_str().unwrap().contains("single line"));

    assert_eq!(t.node("cancel", json!({"uid": "a1"})), (true, json!({"sent": true})));
    assert_eq!(t.node("interrupt", json!({"uid": "a1"})), (true, json!({"sent": true})));
    let (ok, err) = t.node("approve", json!({"uid": "nope"}));
    assert!(!ok && err["error"].as_str().unwrap().contains("no pane for uid nope"));
}

impl Tmux {
    /// Write `pane`'s probe file (contract §5) as the plugin would; `pid` 0
    /// stands for the live server's.
    fn probe(&self, pane: &str, state: &str, pid: u32) {
        let out = Command::new("tmux")
            .arg("-S")
            .arg(&self.socket)
            .args(["display-message", "-p", "#{socket_path}\t#{pid}"])
            .output()
            .unwrap();
        let line = String::from_utf8(out.stdout).unwrap();
        let (socket, live) = line.trim_end().rsplit_once('\t').unwrap();
        let pid = if pid == 0 { live.parse().unwrap() } else { pid };
        let sock: String =
            socket.chars().map(|c| if c.is_ascii_alphanumeric() { c } else { '-' }).collect();
        let dir = self.dir.join("obp/panes").join(sock);
        std::fs::create_dir_all(&dir).unwrap();
        let record = json!({"v": 1, "state": state, "question": "Bash: git push",
            "tool": "Bash", "tool_use_id": "t1", "server_pid": pid, "pane": pane});
        let file = dir.join(format!("{}.json", pane.trim_start_matches('%')));
        std::fs::write(file, record.to_string()).unwrap();
    }
}

#[test]
fn the_probe_outranks_the_screen_and_guards_approve() {
    let Some(t) = Tmux::new() else { return };
    let script = r#"printf 'Do you want to proceed?\n ❯ 1. Yes\n   2. No\n'; read a; echo "got:$a"; sleep 30"#;
    let (ok, r) = t.node("spawn", agent("p1", script));
    assert!(ok, "{r}");
    let pane = r["pane"].as_str().unwrap().to_string();
    wait_for(&t, "p1", "Do you want to proceed?");
    let state = || t.node("state", json!({"uid": "p1"})).1;
    let approve = |req: Value| t.node("approve", req).1["sent"].clone();

    t.probe(&pane, "input", 0);
    assert_eq!(state()["state"], "input", "a question's menu is not an approval");
    assert_eq!(state()["source"], "probe");
    assert_eq!(approve(json!({"uid": "p1"})), false);

    t.probe(&pane, "approve", 1);
    assert_eq!(state()["source"], "screen", "a probe from another server is ignored");

    t.probe(&pane, "approve", 0);
    assert_eq!(
        state(),
        json!({"pane": pane, "state": "approve", "question": "Bash: git push",
               "tool_use_id": "t1", "source": "probe"})
    );
    assert_eq!(approve(json!({"uid": "p1", "tool_use_id": "t0"})), false, "another call");
    assert_eq!(approve(json!({"uid": "p1", "tool_use_id": "t1"})), true);
    assert!(wait_for(&t, "p1", "got:").contains("got:"));
}
