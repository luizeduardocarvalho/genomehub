//go:build agent

package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"time"
)

// SelfSignedLocalhostTLS generates an in-memory self-signed TLS certificate
// valid for 127.0.0.1 and localhost for the throwaway HTTPS spike page.
func SelfSignedLocalhostTLS() (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "localhost",
			Organization: []string{"GenomeHub Agent Spike (Throwaway)"},
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(7 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	privBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privBytes})
	return tls.X509KeyPair(certPEM, keyPEM)
}

// SpikePageHandler serves a self-contained throwaway HTTPS page standing in for
// LabFlux to test Chrome, Firefox, and Safari (127.0.0.1 vs localhost, PNA,
// mixed content, pairing, fetch()-based SSE, cancellation, and run replay).
func SpikePageHandler(defaultAgentPort string) http.Handler {
	if defaultAgentPort == "" {
		defaultAgentPort = "17444"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = fmt.Fprintf(w, spikePageHTML, defaultAgentPort)
	})
	return mux
}

const spikePageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>LabFlux Stand-in — GenomeHub Agent Spike</title>
<style>
  :root { color-scheme: light dark; }
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; max-width: 960px; margin: 24px auto; padding: 0 20px; line-height: 1.45; }
  h1 { font-size: 20px; margin-bottom: 4px; }
  .sub { color: #666; font-size: 13px; margin-bottom: 18px; }
  .grid { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
  @media (max-width: 780px) { .grid { grid-template-columns: 1fr; } }
  .card { border: 1px solid #d0d7de; border-radius: 10px; padding: 16px; }
  .card h2 { font-size: 15px; margin: 0 0 10px 0; }
  label { display: block; font-size: 12px; font-weight: 600; margin-top: 8px; }
  input, select, textarea { width: 100%%; box-sizing: border-box; padding: 7px 9px; margin-top: 4px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 13px; border: 1px solid #8c959f; border-radius: 6px; }
  textarea { min-height: 76px; resize: vertical; }
  .row { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; margin-top: 10px; }
  button, a.btn { display: inline-block; padding: 7px 12px; border-radius: 6px; border: 1px solid #8c959f; background: #f6f8fa; color: #111; font-size: 13px; font-weight: 600; text-decoration: none; cursor: pointer; }
  button.primary { background: #1f883d; color: #fff; border-color: #1f883d; }
  button.danger { background: #cf222e; color: #fff; border-color: #cf222e; }
  pre { background: #0d1117; color: #e6edf3; padding: 12px; border-radius: 8px; overflow: auto; max-height: 300px; font-size: 12px; margin-top: 10px; white-space: pre-wrap; }
  .pill { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #eee; color: #111; }
  .pill.ok { background: #dafbe1; color: #116329; }
  .pill.bad { background: #ffebe9; color: #82071e; }
  .codebox { font-family: ui-monospace, monospace; font-size: 18px; font-weight: 700; letter-spacing: 2px; padding: 6px 10px; background: #fff8c5; color: #24292f; border-radius: 6px; display: inline-block; }
</style>
</head>
<body>
<h1>LabFlux Stand-in (ADR 0008 Spike)</h1>
<div class="sub">Origin: <code id="origin"></code> · Browser: <code id="ua"></code></div>

<div class="grid">
  <div class="card">
    <h2>1. Loopback target &amp; Reachability</h2>
    <label>Agent Host</label>
    <div class="row">
      <select id="agentHost" style="width:auto">
        <option value="127.0.0.1">http://127.0.0.1</option>
        <option value="localhost">http://localhost</option>
      </select>
      <input id="agentPort" value="%s" style="width:90px">
      <button onclick="probeHealth()">Probe /healthz</button>
      <a class="btn" id="startLink" href="genomehub://start">genomehub://start</a>
    </div>
    <div class="row">
      <span>Health:</span> <span id="healthBadge" class="pill">unknown</span>
      <span>Paired:</span> <span id="pairBadge" class="pill">no</span>
    </div>
    <label>Lab Scope (tests multi-lab runs.jsonl isolation)</label>
    <input id="scope" value="lab-moss-2026">
  </div>

  <div class="card">
    <h2>2. Pairing</h2>
    <div class="row">
      <button class="primary" onclick="startPairing()">Start Pairing</button>
      <a class="btn" id="pairProtocolLink" href="#" style="display:none">Open genomehub://pair</a>
      <a class="btn" id="pairApproveLink" href="#" target="_blank" rel="noopener" style="display:none">Open Approval Tab</a>
      <button onclick="clearToken()">Forget Token</button>
    </div>
    <div id="pairCodeArea" style="display:none; margin-top:10px;">
      Confirm this code on the agent approval page: <span class="codebox" id="pairCode"></span>
    </div>
    <div class="row">
      <button onclick="fetchStatus()">GET /v1/status</button>
      <button onclick="fetchUnackedRuns()">GET /v1/runs (unacked)</button>
      <button onclick="ackAllRuns()">POST /v1/runs/ack</button>
    </div>
  </div>
</div>

<div class="card" style="margin-top:16px">
  <h2>3. Run Typed Action (fetch-based SSE stream)</h2>
  <div class="grid">
    <div>
      <label>Action</label>
      <select id="action">
        <option value="status">status</option>
        <option value="verify">verify</option>
        <option value="region">region</option>
        <option value="blast">blast</option>
      </select>
      <label>Sequence Reference (genomehub:vault/... or genomehub:public/...)</label>
      <input id="ref" placeholder="genomehub:vault/moss-2026/Run01@blake3:...">
      <label>Regions (comma-separated, for region)</label>
      <input id="regions" placeholder="chr1:1-100">
      <label>E-value (for blast)</label>
      <input id="evalue" value="1e-5">
    </div>
    <div>
      <label>BLAST Query FASTA (sent directly browser → 127.0.0.1)</label>
      <textarea id="queryFasta" placeholder=">query1&#10;ACGTACGTACGT..."></textarea>
      <div class="row">
        <button class="primary" onclick="runAction()">Start Job</button>
        <button class="danger" id="cancelBtn" onclick="cancelCurrentJob()" disabled>Cancel Job</button>
        <a class="btn" id="openRunLink" href="#" style="display:none">Open Last Run in Terminal</a>
      </div>
    </div>
  </div>
  <pre id="terminal">Ready. Probe /healthz and pair this origin to begin.</pre>
</div>

<div class="card" style="margin-top:16px">
  <h2>4. Unacknowledged Run Records</h2>
  <pre id="runsOut">[]</pre>
</div>

<script>
document.getElementById('origin').textContent = window.location.origin;
document.getElementById('ua').textContent = navigator.userAgent;

const TOKEN_KEY = 'gh_agent_spike_token';
let currentJobId = null;
let lastRuns = [];
let pollTimer = null;

function agentBase() {
  const h = document.getElementById('agentHost').value;
  const p = document.getElementById('agentPort').value.trim();
  return 'http://' + h + ':' + p;
}

function getToken() { return sessionStorage.getItem(TOKEN_KEY) || ''; }
function setToken(t) {
  if (t) sessionStorage.setItem(TOKEN_KEY, t);
  else sessionStorage.removeItem(TOKEN_KEY);
  const b = document.getElementById('pairBadge');
  b.textContent = t ? 'yes' : 'no';
  b.className = 'pill ' + (t ? 'ok' : '');
}
setToken(getToken());

function logLine(msg) {
  const el = document.getElementById('terminal');
  el.textContent += '\n' + msg;
  el.scrollTop = el.scrollHeight;
}
function clearLog(msg) {
  document.getElementById('terminal').textContent = msg;
}

function authHeaders() {
  return {
    'Authorization': 'Bearer ' + getToken(),
    'Content-Type': 'application/json',
  };
}

async function probeHealth() {
  const b = document.getElementById('healthBadge');
  try {
    const r = await fetch(agentBase() + '/healthz', { mode: 'cors' });
    const data = await r.json();
    b.textContent = 'ok (' + data.version + ')';
    b.className = 'pill ok';
    logLine('[healthz] ' + agentBase() + ' -> ' + JSON.stringify(data));
  } catch (err) {
    b.textContent = 'unreachable';
    b.className = 'pill bad';
    logLine('[healthz] FAILED for ' + agentBase() + ': ' + err);
  }
}

function randomCode() {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
  const buf = new Uint8Array(8);
  crypto.getRandomValues(buf);
  let s = '';
  for (let i = 0; i < 8; i++) {
    if (i === 4) s += '-';
    s += chars[buf[i] %% chars.length];
  }
  return s;
}

async function startPairing() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
  const code = randomCode();
  document.getElementById('pairCode').textContent = code;
  document.getElementById('pairCodeArea').style.display = 'block';
  const protoLink = document.getElementById('pairProtocolLink');
  protoLink.href = 'genomehub://pair?origin=' + encodeURIComponent(window.location.origin) + '&code=' + encodeURIComponent(code);
  protoLink.style.display = 'inline-block';

  try {
    const r = await fetch(agentBase() + '/v1/pair/start', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
    });
    const data = await r.json();
    if (!r.ok) throw new Error(data.error || r.status);
    logLine('[pair] pending id=' + data.pair_id + ' code=' + code);
    const appLink = document.getElementById('pairApproveLink');
    appLink.href = data.approval_url;
    appLink.style.display = 'inline-block';

    pollTimer = setInterval(async () => {
      try {
        const er = await fetch(agentBase() + '/v1/pair/exchange', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ pair_id: data.pair_id, code }),
        });
        const ed = await er.json();
        if (er.status === 200 && ed.token) {
          clearInterval(pollTimer); pollTimer = null;
          setToken(ed.token);
          logLine('[pair] APPROVED! Token received for ' + ed.origin);
          fetchStatus();
          fetchUnackedRuns();
        } else if (er.status !== 202) {
          clearInterval(pollTimer); pollTimer = null;
          logLine('[pair] ended (' + er.status + '): ' + JSON.stringify(ed));
        }
      } catch (e) {
        clearInterval(pollTimer); pollTimer = null;
        logLine('[pair] exchange error: ' + e);
      }
    }, 1500);
  } catch (err) {
    logLine('[pair] start failed: ' + err);
  }
}

function clearToken() {
  setToken('');
  logLine('[pair] local session token cleared');
}

async function fetchStatus() {
  try {
    const r = await fetch(agentBase() + '/v1/status', { headers: authHeaders() });
    const data = await r.json();
    logLine('[status ' + r.status + '] ' + JSON.stringify(data, null, 2));
  } catch (err) {
    logLine('[status] error: ' + err);
  }
}

async function runAction() {
  const action = document.getElementById('action').value;
  const scope = document.getElementById('scope').value.trim();
  const ref = document.getElementById('ref').value.trim();
  let params = {};
  if (action === 'verify') {
    params = { ref };
  } else if (action === 'region') {
    const regions = document.getElementById('regions').value.split(',').map(s => s.trim()).filter(Boolean);
    params = { ref, regions };
  } else if (action === 'blast') {
    params = {
      refs: ref ? [ref] : [],
      query_name: 'spike_query.fa',
      query_fasta: document.getElementById('queryFasta').value,
      evalue: document.getElementById('evalue').value.trim(),
    };
  }

  clearLog('[job] starting ' + action + '...');
  try {
    const r = await fetch(agentBase() + '/v1/jobs', {
      method: 'POST',
      headers: authHeaders(),
      body: JSON.stringify({ action, scope, params }),
    });
    const job = await r.json();
    if (!r.ok) {
      logLine('[job] failed (' + r.status + '): ' + JSON.stringify(job));
      return;
    }
    currentJobId = job.id;
    document.getElementById('cancelBtn').disabled = false;
    logLine('[job] started id=' + job.id);
    await streamJobSSE(job.id);
  } catch (err) {
    logLine('[job] error: ' + err);
  } finally {
    currentJobId = null;
    document.getElementById('cancelBtn').disabled = true;
  }
}

async function streamJobSSE(jobId) {
  const resp = await fetch(agentBase() + '/v1/jobs/' + encodeURIComponent(jobId) + '/events', {
    headers: { 'Authorization': 'Bearer ' + getToken() },
  });
  if (!resp.ok || !resp.body) {
    logLine('[sse] failed: HTTP ' + resp.status);
    return;
  }
  const reader = resp.body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let idx;
    while ((idx = buf.indexOf('\n\n')) !== -1) {
      const chunk = buf.slice(0, idx);
      buf = buf.slice(idx + 2);
      let evType = 'message', dataStr = '';
      for (const line of chunk.split('\n')) {
        if (line.startsWith('event:')) evType = line.slice(6).trim();
        else if (line.startsWith('data:')) dataStr += line.slice(5).trim();
      }
      if (!dataStr) continue;
      logLine('[' + evType + '] ' + dataStr);
      if (evType === 'run_record') {
        try {
          const rec = JSON.parse(dataStr);
          if (rec && rec.id) {
            const link = document.getElementById('openRunLink');
            link.href = 'genomehub://open?run=' + encodeURIComponent(rec.id);
            link.style.display = 'inline-block';
          }
        } catch (_) {}
        fetchUnackedRuns();
      }
    }
  }
}

async function cancelCurrentJob() {
  if (!currentJobId) return;
  try {
    const r = await fetch(agentBase() + '/v1/jobs/' + encodeURIComponent(currentJobId), {
      method: 'DELETE',
      headers: authHeaders(),
    });
    logLine('[cancel ' + r.status + '] ' + await r.text());
  } catch (err) {
    logLine('[cancel] error: ' + err);
  }
}

async function fetchUnackedRuns() {
  const scope = document.getElementById('scope').value.trim();
  try {
    const r = await fetch(agentBase() + '/v1/runs?unacked=true&scope=' + encodeURIComponent(scope), {
      headers: authHeaders(),
    });
    const data = await r.json();
    lastRuns = data.runs || [];
    document.getElementById('runsOut').textContent = JSON.stringify(data, null, 2);
  } catch (err) {
    document.getElementById('runsOut').textContent = 'error: ' + err;
  }
}

async function ackAllRuns() {
  if (!lastRuns.length) return;
  const scope = document.getElementById('scope').value.trim();
  const ids = lastRuns.map(r => r.id);
  const r = await fetch(agentBase() + '/v1/runs/ack', {
    method: 'POST',
    headers: authHeaders(),
    body: JSON.stringify({ scope, ids }),
  });
  logLine('[ack ' + r.status + '] ' + await r.text());
  await fetchUnackedRuns();
}
</script>
</body>
</html>`
