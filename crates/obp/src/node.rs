//! `obp node <verb>`: the helper obp-node calls for every tmux operation
//! (contract v0 §4). Each verb reads one JSON object on stdin and writes one JSON
//! value on stdout; failures exit 1 with `{"error": "..."}`.
//!
//! Panes are found by the `@obp_uid` pane option, never by window name.

use crate::scan;
use anyhow::{bail, Context, Result};
use clap::Subcommand;
use obp_agent::probe::{self, Probe, Server};
use obp_agent::{agent, classify, keys};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::io::{Read, Write};
use std::os::unix::process::CommandExt;
use std::process::{Command, ExitCode, Stdio};

pub const CONTRACT: &str = "v0";
const UID_OPTION: &str = "@obp_uid";
/// Starts the line on which a spawn script lists the tagged panes.
const TAGGED: &str = "tagged ";
/// Exact tmux socket to use instead of the default server; passed as `-S`, which has no fallback.
const SOCKET_ENV: &str = "OBP_TMUX_SOCKET";

/// Never a new server, `-N`: a client that a busy server refuses would put one
/// in its place, and nobody could reach the old one's sessions any more.
fn tmux_command() -> Command {
    let mut c = Command::new("tmux");
    if let Some(sock) = std::env::var_os(SOCKET_ENV).filter(|s| !s.is_empty()) {
        c.arg("-S").arg(sock);
    }
    c.arg("-N");
    c
}

#[derive(Subcommand, Clone, Copy, Debug, PartialEq, Eq)]
pub enum Verb {
    /// `{}` → `{"contract": "v0"}`
    Version,
    /// Start an agent in a new window, or return the pane already running `uid`.
    Spawn,
    /// Kill the pane running `uid`; `killed` is false when there was none.
    Kill,
    /// Every pane carrying an obp uid.
    ListPanes,
    /// The on-screen state of the pane running `uid`.
    State,
    /// Pick a menu option, only if an approval menu is still showing.
    Approve,
    /// Send Escape: dismiss the prompt.
    Cancel,
    /// Send Escape: interrupt the running turn.
    Interrupt,
    /// Type one line and submit it.
    Send,
    /// The pane's screen, with `lines` of scrollback before it.
    Capture,
}

#[derive(Deserialize, Debug, PartialEq)]
struct SpawnReq {
    uid: String,
    /// tmux session to open the window in; created when missing.
    session: String,
    /// Window name, for display only.
    name: String,
    cwd: String,
    argv: Vec<String>,
    #[serde(default)]
    env: BTreeMap<String, String>,
}

#[derive(Deserialize, Debug, PartialEq)]
struct UidReq {
    uid: String,
}

#[derive(Deserialize, Debug, PartialEq)]
struct ApproveReq {
    uid: String,
    /// 1-based menu option; the highlighted default when absent.
    #[serde(default)]
    choice: Option<u8>,
    /// The call the caller means to approve; refused unless it is the pending one.
    #[serde(default)]
    tool_use_id: Option<String>,
}

#[derive(Deserialize, Debug, PartialEq)]
struct SendReq {
    uid: String,
    text: String,
}

#[derive(Deserialize, Debug, PartialEq)]
struct CaptureReq {
    uid: String,
    #[serde(default)]
    lines: u32,
}

#[derive(Serialize, Debug, PartialEq)]
struct PaneInfo {
    uid: String,
    pane: String,
    pid: i64,
    command: String,
}

pub fn main(verb: Verb) -> ExitCode {
    let mut input = String::new();
    let out = std::io::stdin()
        .read_to_string(&mut input)
        .context("reading stdin")
        .and_then(|_| dispatch(verb, if input.trim().is_empty() { "{}" } else { &input }));
    match out {
        Ok(v) => {
            println!("{v}");
            ExitCode::SUCCESS
        }
        Err(e) => {
            println!("{}", json!({ "error": format!("{e:#}") }));
            ExitCode::FAILURE
        }
    }
}

fn dispatch(verb: Verb, input: &str) -> Result<Value> {
    Ok(match verb {
        Verb::Version => json!({ "contract": CONTRACT }),
        Verb::Spawn => json!({ "pane": spawn(&parse(input)?)? }),
        Verb::Kill => json!({ "killed": kill(&parse::<UidReq>(input)?.uid)? }),
        Verb::ListPanes => serde_json::to_value(list_panes()?)?,
        Verb::State => state(&parse::<UidReq>(input)?.uid)?,
        Verb::Approve => json!({ "sent": approve(&parse(input)?)? }),
        Verb::Cancel | Verb::Interrupt => {
            press(&pane(&parse::<UidReq>(input)?.uid)?, &keys::escape())?;
            json!({ "sent": true })
        }
        Verb::Send => json!({ "sent": send(&parse(input)?)? }),
        Verb::Capture => json!({ "text": capture(&parse(input)?)? }),
    })
}

fn parse<T: for<'de> Deserialize<'de>>(input: &str) -> Result<T> {
    serde_json::from_str(input).context("parsing request")
}

/// Run tmux and fail on a non-zero exit, returning trimmed stdout.
fn tmux<S: AsRef<str>>(args: &[S]) -> Result<String> {
    let args: Vec<&str> = args.iter().map(AsRef::as_ref).collect();
    let out = tmux_command().args(&args).output().context("running tmux")?;
    if !out.status.success() {
        bail!("tmux {}: {}", args.first().unwrap_or(&""), String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim_end().to_string())
}

/// Run a script of tmux commands and return what it printed, output and errors.
/// Its client has a process group of its own, so that a signal to this one
/// can't cut it short.
fn tmux_script(script: &str) -> Result<(String, String)> {
    let mut child = tmux_command()
        .args(["source-file", "-"])
        .process_group(0)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .context("running tmux")?;
    // Dropped at the end of the statement: tmux reads to EOF before it runs any.
    let sent = child.stdin.take().expect("piped stdin").write_all(script.as_bytes());
    let out = child.wait_with_output().context("running tmux")?;
    let text = |b: &[u8]| String::from_utf8_lossy(b).trim().to_string();
    if out.stderr.is_empty() {
        sent.context("writing to tmux")?;
    }
    Ok((text(&out.stdout), text(&out.stderr)))
}

fn spawn(r: &SpawnReq) -> Result<String> {
    if r.argv.is_empty() {
        bail!("argv is empty");
    }
    if !tmux_keeps(&r.session) {
        bail!("tmux can't address a session named {:?}", r.session);
    }
    // Not the exit status: a hook of the user's that fails sets it too.
    let (out, errors) = tmux_script(&spawn_script(r))?;
    let opened = out.lines().next().filter(|l| l.starts_with('%'));
    let tagged: Vec<&str> = match out.lines().last().and_then(|l| l.strip_prefix(TAGGED)) {
        Some(panes) => panes.split_whitespace().collect(),
        None => Vec::new(),
    };
    match (opened, tagged.first().copied()) {
        (Some(pane), _) if tagged != [pane] => {
            retag(&r.uid, pane, &tagged)?;
            Ok(pane.to_string())
        }
        (Some(pane), _) | (None, Some(pane)) => Ok(pane.to_string()),
        (None, None) => bail!("tmux opened no pane: {errors}"),
    }
}

/// Whether tmux keeps `name` for a session and finds it again. The rule is in
/// the contract (§2); `obp-kube up` has the same.
fn tmux_keeps(name: &str) -> bool {
    !name.is_empty()
        && !name.starts_with('$')
        && !name.contains(|c: char| c.is_control() || ".:;#\\".contains(c))
}

/// Move the tag to `pane`, which was opened, from `tagged`, which the script
/// took for it: a hook that opens panes, or waits, can come between.
fn retag(uid: &str, pane: &str, tagged: &[&str]) -> Result<()> {
    match tmux(&["set-option", "-p", "-t", pane, UID_OPTION, uid]) {
        Err(e) if !e.to_string().contains("can't find pane") => return Err(e),
        _ => {} // or its agent has ended already
    }
    let still = format!("#{{==:#{{{UID_OPTION}}},{}}}", operand(uid));
    for other in tagged.iter().filter(|p| **p != pane) {
        let untag = format!("set-option -p -u -t {other} {UID_OPTION}");
        // Unless its own spawn has tagged it meanwhile, or it has closed.
        let _ = tmux(&["if-shell", "-F", "-t", other, &still, &untag]);
    }
    Ok(())
}

/// The tmux script that opens `r` detached and tags its pane, unless `uid` runs
/// already. It prints the id of a pane it opened, and last which panes have the
/// tag. tmux runs a script without letting another client in between, so what
/// it asks still holds when it acts.
fn spawn_script(r: &SpawnReq) -> String {
    let panes = format!(
        "#{{S:#{{W:#{{P:#{{?#{{==:#{{{UID_OPTION}}},{}}},#{{pane_id}} ,}}}}}}}}",
        operand(&r.uid)
    );
    let running = quote(&panes);
    let has_session =
        quote(&format!("#{{S:#{{?#{{==:#{{session_name}},{}}},1,}}}}", operand(&r.session)));
    let window = open_script(r, "new-window -a", &format!("={}:{{end}}", r.session));
    let new = format!("new-session -s {}", quote(&literal(&r.session)));
    let session = open_script(r, &new, &format!("={}:", r.session));
    format!(
        "if-shell -F {running} {{ }} \
         {{ if-shell -F {has_session} {{ {window} }} {{ {session} }} }}\n\
         display-message -p {}\n",
        quote(&format!("{TAGGED}{panes}")),
    )
}

/// `target` is where the pane is once it is open, hooks aside. A tag that is
/// there already stays: it can only be another agent's.
fn open_script(r: &SpawnReq, verb: &str, target: &str) -> String {
    let mut a = vec![verb.to_string(), "-d -P -F".into(), quote("#{pane_id}")];
    if verb.starts_with("new-window") {
        a.extend(["-t".into(), quote(target)]);
    }
    a.extend(["-n".into(), quote(&literal(&r.name)), "-c".into(), quote(&literal(&r.cwd))]);
    for (k, v) in &r.env {
        a.extend(["-e".into(), quote(&format!("{k}={v}"))]);
    }
    a.push("--".into());
    a.extend(r.argv.iter().map(|s| quote(s)));
    a.push(format!("; set-option -p -oq -t {} {UID_OPTION} {}", quote(target), quote(&r.uid)));
    a.join(" ")
}

/// `s` as text in a tmux format, for the options that expand one. `##` is a `#`
/// there, but not before a `[`: that starts a style, which stays as it is.
fn literal(s: &str) -> String {
    let (mut out, mut hashes) = (String::new(), 0);
    for c in s.chars() {
        if c == '#' {
            hashes += 1;
            continue;
        }
        out.push_str(&"#".repeat(if c == '[' { hashes } else { 2 * hashes }));
        out.push(c);
        hashes = 0;
    }
    out + &"#".repeat(2 * hashes)
}

/// `s` as one side of a comparison in a tmux format.
fn operand(s: &str) -> String {
    literal(s).replace(',', "#,").replace('}', "#}")
}

/// `s` as one word of a tmux script. Everything tmux could read as syntax goes
/// in octal, newlines too: it drops the spaces that follow a raw one.
fn quote(s: &str) -> String {
    let mut out = String::from("\"");
    for c in s.chars() {
        if c.is_ascii() && !c.is_ascii_alphanumeric() && !" _-+=:,./@%".contains(c) {
            out.push_str(&format!("\\{:03o}", c as u32));
        } else {
            out.push(c);
        }
    }
    out.push('"');
    out
}

fn kill(uid: &str) -> Result<bool> {
    match pane_of(uid)? {
        Some(p) => tmux(&["kill-pane", "-t", &p.pane]).map(|_| true),
        None => Ok(false),
    }
}

fn list_panes() -> Result<Vec<PaneInfo>> {
    let fmt = format!("#{{pane_id}}\t#{{{UID_OPTION}}}\t#{{pane_pid}}\t#{{pane_current_command}}");
    // Without an answer this is an error, not an empty list: a busy server says
    // "no server running" too, and the node would end every agent at once.
    Ok(parse_panes(&tmux(&["list-panes", "-a", "-F", &fmt])?))
}

fn parse_panes(listing: &str) -> Vec<PaneInfo> {
    listing
        .lines()
        .filter_map(|l| {
            let f: Vec<&str> = l.splitn(4, '\t').collect();
            let [pane, uid, pid, command] = f[..] else { return None };
            (!uid.is_empty()).then(|| PaneInfo {
                uid: uid.into(),
                pane: pane.into(),
                pid: pid.parse().unwrap_or(0),
                command: command.into(),
            })
        })
        .collect()
}

fn pane_of(uid: &str) -> Result<Option<PaneInfo>> {
    Ok(list_panes()?.into_iter().find(|p| p.uid == uid))
}

fn pane(uid: &str) -> Result<String> {
    Ok(pane_of(uid)?.with_context(|| format!("no pane for uid {uid}"))?.pane)
}

/// The usable probe of a pane on the server this helper talks to.
fn probe_of(pane: &str) -> Option<Probe> {
    let line = tmux(&["display-message", "-p", probe::SERVER_FORMAT]).ok()?;
    probe::read(&Server::parse(&line)?, pane)
}

fn press(pane: &str, seq: &[keys::Keys]) -> Result<()> {
    for k in seq {
        let mut args = vec!["send-keys", "-t", pane];
        args.extend(k.args());
        tmux(&args)?;
    }
    Ok(())
}

/// Re-read the screen right before sending, so a menu that closed since the caller looked
/// never receives a stray keystroke. `false` when there was no menu to answer.
fn approve(r: &ApproveReq) -> Result<bool> {
    if r.choice.is_some_and(|c| !(1..=9).contains(&c)) {
        bail!("choice must be 1-9");
    }
    let info = pane_of(&r.uid)?.with_context(|| format!("no pane for uid {}", r.uid))?;
    let (pane, kind) = (info.pane, agent::kind_of(&info.command));
    let probe = probe_of(&pane);
    let screen = tmux(&["capture-pane", "-p", "-t", &pane])?;
    let pending = probe.as_ref().map(|p| p.tool_use_id.as_str());
    let named = r.tool_use_id.as_deref().is_none_or(|id| pending == Some(id));
    if !named || !probe::approvable(kind, &screen, probe.as_ref()) {
        return Ok(false);
    }
    press(&pane, &keys::approve(kind, r.choice))?;
    Ok(true)
}

fn send(r: &SendReq) -> Result<bool> {
    if r.text.contains(['\n', '\r']) {
        bail!("text must be a single line: a newline would submit it early");
    }
    if r.text.trim().is_empty() {
        bail!("text is empty");
    }
    press(&pane(&r.uid)?, &keys::send(&r.text))?;
    Ok(true)
}

fn capture(r: &CaptureReq) -> Result<String> {
    let pane = pane(&r.uid)?;
    let start = format!("-{}", r.lines);
    let mut args = vec!["capture-pane", "-p", "-t", pane.as_str()];
    if r.lines > 0 {
        args.extend(["-S", &start]);
    }
    tmux(&args)
}

fn state(uid: &str) -> Result<Value> {
    let p = pane_of(uid)?.with_context(|| format!("no pane for uid {uid}"))?;
    let screen = tmux(&["capture-pane", "-p", "-t", &p.pane])?;
    let o = scan::observe(agent::kind_of(&p.command), &screen, probe_of(&p.pane).as_ref());
    Ok(json!({
        "pane": p.pane,
        "state": classify::label(o.state),
        "question": o.question,
        "tool_use_id": o.tool_use_id,
        "source": o.source,
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn req() -> SpawnReq {
        serde_json::from_str(
            r#"{"uid":"u1","session":"demo","name":"agent-a","cwd":"/w","argv":["claude","-p","go"],
                "env":{"OBP_POD_UID":"u1"},"futureField":true}"#,
        )
        .unwrap()
    }

    #[test]
    fn spawn_request_tolerates_unknown_fields_and_defaults_env() {
        let r: SpawnReq = serde_json::from_str(r#"{"uid":"u","session":"s","name":"n","cwd":"/","argv":["x"]}"#).unwrap();
        assert!(r.env.is_empty());
        assert_eq!(req().env["OBP_POD_UID"], "u1");
    }

    #[test]
    fn spawn_opens_and_tags_in_one_script() {
        let a = spawn_script(&req());
        assert!(a.contains(
            concat!(
                r##"{ new-window -a -d -P -F "\043\173pane_id\175" -t "=demo:\173end\175" "##,
                r##"-n "agent-a" -c "/w" -e "OBP_POD_UID=u1" -- "claude" "-p" "go" "##,
                r##"; set-option -p -oq -t "=demo:\173end\175" @obp_uid "u1" }"##,
            )
        ), "{a}");
        assert!(a.contains(r##"{ new-session -s "demo" -d -P -F "\043\173pane_id\175" -n "agent-a""##), "{a}");
        assert!(a.contains("; set-option -p -oq -t \"=demo:\" @obp_uid \"u1\" } }\n"), "{a}");
    }

    #[test]
    fn quote_leaves_nothing_for_tmux_to_read() {
        assert_eq!(quote("a b/c-d_1.2"), r#""a b/c-d_1.2""#);
        assert_eq!(quote("\"$~#{;}\\\n"), r#""\042\044\176\043\173\073\175\134\012""#);
        assert_eq!(quote("❯ é"), "\"❯ é\"");
        assert_eq!(literal("a#b"), "a##b");
        assert_eq!(literal("#a#[b##[c#"), "##a#[b##[c##");
        assert_eq!(operand("a#b, {c}"), "a##b#, {c#}");
    }

    #[test]
    fn spawn_refuses_a_session_tmux_cannot_address() {
        for name in ["", "a:b", "a.b", "$1", "team\\api", "C#", "a;b", "a\tb", "a\u{85}b"] {
            let e = dispatch(Verb::Spawn, &json!({"uid": "u", "session": name, "name": "n",
                "cwd": "/", "argv": ["x"]}).to_string());
            assert!(e.unwrap_err().to_string().contains("can't address"), "{name}");
        }
    }

    #[test]
    fn list_panes_keeps_only_obp_panes() {
        let listing = "%1\tu1\t42\tclaude\n%2\t\t43\tzsh\n%3\tu3\tx\tcodex\nbroken";
        let panes = parse_panes(listing);
        assert_eq!(panes.len(), 2);
        assert_eq!(panes[0], PaneInfo { uid: "u1".into(), pane: "%1".into(), pid: 42, command: "claude".into() });
        assert_eq!(panes[1].pid, 0);
    }

    #[test]
    fn version_needs_no_input() {
        assert_eq!(dispatch(Verb::Version, "{}").unwrap(), json!({"contract": "v0"}));
    }

    #[test]
    fn action_requests_validate_before_touching_tmux() {
        assert!(dispatch(Verb::Approve, r#"{"uid":"u","choice":12}"#).unwrap_err().to_string().contains("1-9"));
        let multi = dispatch(Verb::Send, r#"{"uid":"u","text":"a\nb"}"#).unwrap_err().to_string();
        assert!(multi.contains("single line"), "{multi}");
        assert!(dispatch(Verb::Send, r#"{"uid":"u","text":"  "}"#).is_err());
    }

    #[test]
    fn malformed_requests_are_errors() {
        assert!(dispatch(Verb::Kill, "{}").is_err());
        assert!(dispatch(Verb::Spawn, "not json").is_err());
    }
}
