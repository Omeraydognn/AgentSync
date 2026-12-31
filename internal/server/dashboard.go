package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
)

// dashboardCSP allows only the dashboard's own inline script and style to run.
var dashboardCSP = func() string {
	hash := func(open, close string) string {
		body := dashboardHTML[strings.Index(dashboardHTML, open)+len(open) : strings.Index(dashboardHTML, close)]
		sum := sha256.Sum256([]byte(body))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'none'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; script-src " +
		hash("<script>", "</script>") + "; style-src " + hash("<style>", "</style>")
}()

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", dashboardCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(dashboardHTML))
}

const dashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>AgentSync Live Coordination Dashboard</title>
<style>
  :root { color-scheme: dark; --bg:#0b0f17; --card:#131a26; --border:#233046; --text:#e5ecf6; --muted:#8b9bb4; --ok:#22c55e; --warn:#f59e0b; --accent:#38bdf8; }
  body { margin:0; font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; background:var(--bg); color:var(--text); padding:24px; }
  header { display:flex; justify-content:space-between; align-items:center; margin-bottom:20px; border-bottom:1px solid var(--border); padding-bottom:14px; }
  h1 { margin:0; font-size:20px; letter-spacing:-0.01em; }
  .pill { font-size:12px; padding:4px 10px; border-radius:999px; background:#102a1d; color:var(--ok); border:1px solid #1d4d32; }
  .pill.warn { background:#2a2010; color:var(--warn); border-color:#5c4214; }
  .auth-box { display:none; background:var(--card); border:1px solid var(--border); border-radius:12px; padding:18px; margin-bottom:20px; max-width:480px; }
  .auth-box input { width:100%; box-sizing:border-box; padding:10px 12px; margin:10px 0; border-radius:8px; border:1px solid var(--border); background:#0b1220; color:var(--text); font-size:14px; }
  .auth-box button { padding:8px 16px; border-radius:8px; border:none; background:var(--accent); color:#04111d; font-weight:600; cursor:pointer; }
  .stats { display:grid; grid-template-columns:repeat(auto-fit,minmax(160px,1fr)); gap:12px; margin-bottom:24px; }
  .stat { background:var(--card); border:1px solid var(--border); border-radius:10px; padding:14px; }
  .stat .label { color:var(--muted); font-size:12px; }
  .stat .val { font-size:26px; font-weight:700; margin-top:4px; }
  .ws { background:var(--card); border:1px solid var(--border); border-radius:12px; padding:16px; margin-bottom:16px; }
  .ws h2 { margin:0 0 12px 0; font-size:16px; color:var(--accent); }
  table { width:100%; border-collapse:collapse; font-size:13px; margin-top:8px; }
  th, td { text-align:left; padding:8px; border-bottom:1px solid var(--border); }
  th { color:var(--muted); font-weight:600; }
  code { background:#0b1220; padding:2px 6px; border-radius:5px; font-size:12px; }
  .empty { color:var(--muted); font-size:13px; }
</style>
</head>
<body>
  <header>
    <h1>AgentSync — Live Coordination</h1>
    <span class="pill" id="status">LIVE</span>
  </header>
  <div class="auth-box" id="authBox">
    <strong>Team Token Required</strong>
    <p class="empty">Enter your <code>AGENTSYNC_TOKEN</code> to view live workspaces and locks.</p>
    <input id="tokenInput" type="password" placeholder="Paste AGENTSYNC_TOKEN..." />
    <button id="connect">Connect</button>
  </div>
  <div class="stats" id="stats"></div>
  <div id="workspaces"></div>
<script>
const params = new URLSearchParams(location.search);
const wsParam = params.get("workspace") || "";
let token = sessionStorage.getItem("agentsync_token") || "";

// Names, intents and paths come from other people: always escape them.
function esc(v) {
  return String(v ?? "").replace(/[&<>"']/g, c => "&#" + c.charCodeAt(0) + ";");
}
document.getElementById("connect").addEventListener("click", saveToken);

function saveToken() {
  token = document.getElementById("tokenInput").value.trim();
  sessionStorage.setItem("agentsync_token", token);
  refresh();
}

async function refresh() {
  try {
    const q = new URLSearchParams();
    if (wsParam) q.set("workspace", wsParam);
    const qs = q.toString();
    const url = qs ? "/api/v1/overview?" + qs : "/api/v1/overview";
    const res = await fetch(url, token ? {headers: {Authorization: "Bearer " + token}} : {});
    const pill = document.getElementById("status");
    const authBox = document.getElementById("authBox");
    if (res.status === 401) {
      pill.textContent = "TOKEN REQUIRED";
      pill.className = "pill warn";
      authBox.style.display = "block";
      return;
    }
    if (!res.ok) {
      pill.textContent = "HTTP " + res.status;
      pill.className = "pill warn";
      return;
    }
    authBox.style.display = "none";
    pill.textContent = "LIVE";
    pill.className = "pill";

    const data = await res.json();
    const m = data.metrics || {};
    document.getElementById("stats").innerHTML = [
      ["Workspaces", m.active_workspaces || 0],
      ["Active Agents", m.active_peers || 0],
      ["Active Symbol Locks", m.active_locks || 0],
      ["Locks Granted", m.locks_granted_total || 0],
      ["Conflicts Prevented", m.locks_denied_total || 0],
      ["Patches Relayed", m.patches_relayed_total || 0],
    ].map(([k,v]) => '<div class="stat"><div class="label">'+k+'</div><div class="val">'+Number(v)+'</div></div>').join("");

    const wss = data.workspaces || [];
    if (!wss.length) {
      document.getElementById("workspaces").innerHTML = '<div class="ws"><p class="empty">No room selected. To see your team\'s live locks, open <code>/?workspace=&lt;your-workspace-id&gt;</code> (shown by <code>agentsync status</code>).</p></div>';
      return;
    }
    document.getElementById("workspaces").innerHTML = wss.map(ws => {
      const agents = (ws.active_agents || []).map(a =>
        '<tr><td>'+esc(a.developer)+'</td><td><code>'+esc(a.agent)+'</code></td><td>'+esc(a.git_branch||'-')+'</td><td>'+(a.active_locks||[]).length+'</td></tr>'
      ).join("") || '<tr><td colspan="4" class="empty">No active agents</td></tr>';
      const locks = (ws.active_locks || []).map(l =>
        '<tr><td><code>'+esc(l.file_path)+'::'+esc(l.symbol_name)+'</code></td><td>'+esc(l.developer)+' ('+esc(l.agent)+')</td><td>'+esc(l.intent)+'</td></tr>'
      ).join("") || '<tr><td colspan="3" class="empty">No active locks</td></tr>';
      return '<div class="ws"><h2>Workspace: '+esc(ws.workspace_id)+' ('+Number(ws.total_agents||0)+' connected)</h2>' +
        '<table><thead><tr><th>Developer</th><th>Agent</th><th>Branch</th><th>Locks</th></tr></thead><tbody>'+agents+'</tbody></table>' +
        '<table><thead><tr><th>Locked Symbol</th><th>Owner</th><th>Intent</th></tr></thead><tbody>'+locks+'</tbody></table></div>';
    }).join("");
  } catch (e) {
    const pill = document.getElementById("status");
    pill.textContent = "OFFLINE";
    pill.className = "pill warn";
  }
}
refresh();
setInterval(refresh, 3000);
</script>
</body>
</html>
`
