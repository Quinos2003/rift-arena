import {
  decodeAccount,
  decodeMatchEnd,
  decodeReject,
  decodeQueue,
  decodeReplayStream,
  decodeTimestamp,
  decodeWelcome,
  encodeHello,
  encodeSpectate,
  encodePing,
  EV_KILL,
  EV_SHOT,
  FLAG_ALIVE,
  weaponOf,
  MSG_ACCOUNT,
  MSG_MATCH_END,
  MSG_REJECT,
  REJECT_AUTH,
  rejectMessage,
  SPECTATOR_ID,
  MSG_PONG,
  MSG_QUEUE,
  MSG_SNAPSHOT,
  MSG_WELCOME,
  msgType,
} from "./protocol";
import type { RosterEntry } from "./protocol";
import { Predictor } from "./predict";
import { ReplayPlayer } from "./replay";
import {
  aimFromAngle,
  angleFromAim,
  BTN_DOWN,
  BTN_FIRE,
  BTN_LEFT,
  BTN_RIGHT,
  BTN_UP,
  btnSelect,
  WEAPONS,
  MAX_HP,
  PLAYER_RADIUS,
  SUB_PX,
  TICK_RATE,
} from "./sim";

const TEAM_COLORS = ["#4cc2ff", "#ff7a59"];
const STEP = 1 / TICK_RATE;

const canvas = document.getElementById("game") as HTMLCanvasElement;
const ctx = canvas.getContext("2d")!;
const panel = document.getElementById("panel")!;
const statusEl = document.getElementById("status")!;
const nameEl = document.getElementById("name") as HTMLInputElement;
const playBtn = document.getElementById("play") as HTMLButtonElement;
const watchBtn = document.getElementById("watch") as HTMLButtonElement;
const replaysBtn = document.getElementById("replays") as HTMLButtonElement;
const replayList = document.getElementById("replay-list")!;

nameEl.value = localStorage.getItem("rift.name") ?? "";
// Accounts are kept per profile so two windows on one machine can be two
// players: open the second with ?profile=2.
const profile = new URLSearchParams(location.search).get("profile") ?? "default";
const accountKey = `rift.account.${profile}`;
interface SavedAccount {
  id: string;
  secret: string;
}
function loadAccount(): SavedAccount | undefined {
  try {
    const a = JSON.parse(localStorage.getItem(accountKey) ?? "null");
    return a && typeof a.id === "string" && typeof a.secret === "string" ? a : undefined;
  } catch {
    return undefined;
  }
}
let rejected = false;
// Watching a live match: no inputs, only snapshot acks; the server shows
// spectators the match a few seconds behind real time.
let watching = false;
let matchEnded = false;
let reconnects = 0;
const MAX_RECONNECTS = 5;

let ws: WebSocket | undefined;
let pred: Predictor | undefined;
let replay: ReplayPlayer | undefined;
let roster = new Map<number, RosterEntry>();
let rtt = 0;
let pingTimer = 0;

interface Tracer {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  team: number;
  until: number;
}
interface Feed {
  text: string;
  until: number;
}
let tracers: Tracer[] = [];
let feed: Feed[] = [];

const keys = new Set<string>();
let mouse = { x: 0, y: 0 };
let firing = false;

// Selected weapon is sent every tick; re-selecting the held weapon is a no-op
// on the server, so a lost input never leaves the selection behind.
let weapon = 0;

addEventListener("keydown", (e) => {
  if (replay && replayKey(replay, e.code)) {
    e.preventDefault();
    return;
  }
  keys.add(e.code);
  const n = ["Digit1", "Digit2", "Digit3"].indexOf(e.code);
  if (n >= 0 && n < WEAPONS.length) weapon = n;
});
addEventListener("keyup", (e) => keys.delete(e.code));
addEventListener("blur", () => {
  keys.clear();
  firing = false;
});
canvas.addEventListener("mousemove", (e) => (mouse = { x: e.offsetX, y: e.offsetY }));
canvas.addEventListener("mousedown", (e) => {
  if (e.button !== 0) return;
  if (replay) {
    seekFromBar(replay, e.offsetX * devicePixelRatio, e.offsetY * devicePixelRatio);
    return;
  }
  firing = true;
});
addEventListener("mouseup", (e) => e.button === 0 && (firing = false));
canvas.addEventListener("contextmenu", (e) => e.preventDefault());

function setStatus(s: string) {
  statusEl.textContent = s;
}

function showPanel(show: boolean) {
  panel.classList.toggle("hidden", !show);
}

function connect(watch = false) {
  watching = watch;
  const name = nameEl.value.trim() || "player";
  localStorage.setItem("rift.name", name);
  const proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(`${proto}://${location.host}/ws`);
  ws.binaryType = "arraybuffer";
  playBtn.disabled = true;
  watchBtn.disabled = true;
  setStatus("Connecting...");
  rejected = false;
  const saved = loadAccount();
  ws.onopen = () => {
    if (watch) {
      ws!.send(encodeSpectate(new URLSearchParams(location.search).get("match") ?? ""));
      setStatus("Looking for a live match...");
    } else {
      ws!.send(encodeHello(name, saved?.id ?? "", saved?.secret ?? ""));
      setStatus("Searching for a match...");
    }
    pingTimer = window.setInterval(() => ws?.readyState === WebSocket.OPEN && ws.send(encodePing(Math.floor(performance.now()))), 1000);
  };
  ws.onmessage = (ev) => onMessage(new Uint8Array(ev.data as ArrayBuffer));
  ws.onclose = () => {
    clearInterval(pingTimer);
    playBtn.disabled = false;
    watchBtn.disabled = false;
    if (rejected) return; // the reject message is already on screen
    if (pred && matchEnded) return; // match-end screen is showing
    if (pred && !watching && reconnects < MAX_RECONNECTS) {
      // Mid-match drop: the server keeps our seat for a grace period, and a
      // Hello with the same account puts us back into it.
      reconnects++;
      setStatus(`Connection lost. Reconnecting (${reconnects}/${MAX_RECONNECTS})...`);
      showPanel(true);
      window.setTimeout(connect, 1000);
      return;
    }
    if (pred) {
      setStatus("Disconnected.");
      showPanel(true);
    } else {
      setStatus("Disconnected. Is riftd running?");
    }
    pred = undefined;
  };
}

function onMessage(b: Uint8Array) {
  switch (msgType(b)) {
    case MSG_ACCOUNT: {
      const a = decodeAccount(b);
      if (a.secret) localStorage.setItem(accountKey, JSON.stringify({ id: a.accountId, secret: a.secret }));
      setStatus(`Signed in (rating ${a.rating}, ${a.games} games). Searching for a match...`);
      break;
    }
    case MSG_REJECT: {
      const r = decodeReject(b);
      rejected = true;
      if (r.code === REJECT_AUTH) localStorage.removeItem(accountKey);
      setStatus(rejectMessage(r));
      showPanel(true);
      break;
    }
    case MSG_QUEUE: {
      const q = decodeQueue(b);
      setStatus(`In queue: ${q.waiting} waiting, ${q.needed} needed. Rating window ±${q.window}`);
      break;
    }
    case MSG_WELCOME: {
      const w = decodeWelcome(b);
      watching = w.playerId === SPECTATOR_ID;
      pred = new Predictor(w);
      matchEnded = false;
      reconnects = 0;
      roster = new Map(w.roster.map((r) => [r.id, r]));
      tracers = [];
      feed = [];
      showPanel(false);
      break;
    }
    case MSG_SNAPSHOT:
      // A spectator only acks, so the server can send deltas.
      if (pred?.handleSnapshot(b, performance.now()) && watching && ws?.readyState === WebSocket.OPEN) {
        ws.send(pred.inputPacket());
      }
      break;
    case MSG_PONG:
      rtt = performance.now() - decodeTimestamp(b);
      break;
    case MSG_MATCH_END: {
      matchEnded = true;
      const m = decodeMatchEnd(b);
      if (watching) {
        const who = m.winner === -1 ? "Draw" : `${m.winner === 0 ? "Blue" : "Orange"} team wins`;
        setStatus(`Match over. ${who} ${m.score[0]} : ${m.score[1]}`);
        showPanel(true);
        break;
      }
      const mine = pred?.team ?? 0;
      const result = m.winner === -1 ? "Draw" : m.winner === mine ? "Victory" : "Defeat";
      const delta = m.ratingAfter - m.ratingBefore;
      setStatus(
        `${result} ${m.score[0]} : ${m.score[1]}. Rating ${m.ratingBefore} -> ${m.ratingAfter} (${delta >= 0 ? "+" : ""}${delta}, RD ${m.rd})`,
      );
      playBtn.textContent = "Play again";
      showPanel(true);
      break;
    }
  }
}

playBtn.onclick = () => {
  pred = undefined;
  replay = undefined;
  connect();
};
watchBtn.onclick = () => {
  pred = undefined;
  replay = undefined;
  connect(true);
};
replaysBtn.onclick = () => void listReplays();

// --- replay viewer --------------------------------------------------------

interface ReplaySummary {
  id: string;
  arena: string;
  ticks: number;
  players: string[];
  endedEarly: boolean;
}

function clock(ticks: number): string {
  const secs = Math.max(0, Math.ceil(ticks / TICK_RATE));
  return `${String(Math.floor(secs / 60)).padStart(2, "0")}:${String(secs % 60).padStart(2, "0")}`;
}

async function listReplays() {
  replayList.replaceChildren();
  setStatus("Loading replays...");
  let list: ReplaySummary[];
  try {
    const res = await fetch("/api/replays");
    if (!res.ok) throw new Error(String(res.status));
    list = await res.json();
  } catch {
    setStatus("Could not load the replay list.");
    return;
  }
  setStatus(list.length ? "Pick a match to watch." : "No replays yet. Play a match first.");
  for (const r of list) {
    const b = document.createElement("button");
    b.className = "replay";
    // textContent, never innerHTML: player names come from other players.
    b.textContent = `${r.arena}  ${clock(r.ticks)}${r.endedEarly ? " (ended early)" : ""}  ${r.players.join(", ")}`;
    b.onclick = () => void openReplay(r.id);
    replayList.append(b);
  }
}

async function openReplay(id: string) {
  setStatus("Loading replay...");
  try {
    const res = await fetch(`/api/replays/${encodeURIComponent(id)}`);
    if (res.status === 503) {
      setStatus("The server is busy rendering replays. Try again in a moment.");
      return;
    }
    if (!res.ok) throw new Error(String(res.status));
    const p = new ReplayPlayer(decodeReplayStream(new Uint8Array(await res.arrayBuffer())));
    ws?.close();
    pred = undefined;
    replay = p;
    roster = new Map(p.roster.map((r) => [r.id, r]));
    tracers = [];
    feed = [];
    replayList.replaceChildren();
    showPanel(false);
  } catch {
    setStatus("That replay is not available.");
  }
}

function closeReplay() {
  replay = undefined;
  setStatus("");
  showPanel(true);
}

const SEEK_TICKS = 5 * TICK_RATE;

/** Handles a replay control key; returns false for keys it does not use. */
function replayKey(p: ReplayPlayer, code: string): boolean {
  switch (code) {
    case "Space":
      p.togglePlay();
      return true;
    case "ArrowLeft":
      p.seek(p.time - SEEK_TICKS);
      return true;
    case "ArrowRight":
      p.seek(p.time + SEEK_TICKS);
      return true;
    case "Minus":
    case "BracketLeft":
      p.slower();
      return true;
    case "Equal":
    case "BracketRight":
      p.faster();
      return true;
    case "Escape":
      closeReplay();
      return true;
  }
  return false;
}

// Progress bar geometry, in canvas pixels.
function barRect() {
  const dpr = devicePixelRatio;
  return { x: 12 * dpr, y: canvas.height - 26 * dpr, w: canvas.width - 24 * dpr, h: 8 * dpr };
}

function seekFromBar(p: ReplayPlayer, x: number, y: number) {
  const b = barRect();
  if (y < b.y - 8 * devicePixelRatio || y > b.y + b.h + 8 * devicePixelRatio) return;
  const f = Math.min(1, Math.max(0, (x - b.x) / b.w));
  p.seek(p.firstTick + f * (p.lastTick - p.firstTick));
}

function drawReplayHud(p: ReplayPlayer) {
  const dpr = devicePixelRatio;
  const b = barRect();
  const f = (p.time - p.firstTick) / Math.max(1, p.lastTick - p.firstTick);
  ctx.fillStyle = "#21262d";
  ctx.fillRect(b.x, b.y, b.w, b.h);
  ctx.fillStyle = "#4cc2ff";
  ctx.fillRect(b.x, b.y, b.w * f, b.h);
  ctx.font = `${12 * dpr}px system-ui`;
  ctx.textAlign = "left";
  ctx.fillStyle = "#e6edf3";
  const state = p.ended ? "ended" : p.playing ? "playing" : "paused";
  ctx.fillText(
    `REPLAY ${clock(p.time - p.firstTick)} / ${clock(p.lastTick - p.firstTick)}  ${p.speed}x  ${state}   ` +
      "space play/pause   arrows 5 s   - + speed   click bar to seek   esc exit",
    12 * dpr,
    b.y - 8 * dpr,
  );
}

const replayParam = new URLSearchParams(location.search).get("replay");
if (replayParam) void openReplay(replayParam);
nameEl.addEventListener("keydown", (e) => e.key === "Enter" && connect());

// --- view transform -------------------------------------------------------

let scale = 1;
let originX = 0;
let originY = 0;

function layout() {
  canvas.width = innerWidth * devicePixelRatio;
  canvas.height = innerHeight * devicePixelRatio;
  canvas.style.width = `${innerWidth}px`;
  canvas.style.height = `${innerHeight}px`;
}
addEventListener("resize", layout);
layout();

function fit() {
  const v = pred ?? replay;
  const aw = v ? v.arena.width : 2000 * SUB_PX;
  const ah = v ? v.arena.height : 1200 * SUB_PX;
  scale = Math.min(canvas.width / aw, (canvas.height - 40 * devicePixelRatio) / ah) * 0.97;
  originX = (canvas.width - aw * scale) / 2;
  originY = (canvas.height - ah * scale) / 2 + 16 * devicePixelRatio;
}

const sx = (x: number) => originX + x * scale;
const sy = (y: number) => originY + y * scale;

function mouseWorld() {
  return { x: (mouse.x * devicePixelRatio - originX) / scale, y: (mouse.y * devicePixelRatio - originY) / scale };
}

// --- simulation loop -----------------------------------------------------

function sampleButtons(): number {
  let b = 0;
  if (keys.has("KeyW") || keys.has("ArrowUp")) b |= BTN_UP;
  if (keys.has("KeyS") || keys.has("ArrowDown")) b |= BTN_DOWN;
  if (keys.has("KeyA") || keys.has("ArrowLeft")) b |= BTN_LEFT;
  if (keys.has("KeyD") || keys.has("ArrowRight")) b |= BTN_RIGHT;
  if (firing) b |= BTN_FIRE;
  return b | btnSelect(weapon);
}

let last = performance.now();
let acc = 0;

function frame(now: number) {
  const dt = Math.min(0.25, (now - last) / 1000);
  last = now;
  fit();
  if (pred && pred.latest) {
    pred.advance(dt);
    acc += dt;
    if (watching) acc = 0; // spectators send no inputs
    while (acc >= STEP) {
      acc -= STEP;
      const m = mouseWorld();
      const aim = aimFromAngle(Math.atan2(m.y - pred.pos.y, m.x - pred.pos.x));
      pred.step(sampleButtons(), aim);
      if (ws?.readyState === WebSocket.OPEN) ws.send(pred.inputPacket());
    }
    pred.decaySmoothing(dt);
    consumeEvents(now);
  } else if (replay) {
    replay.advance(dt);
    consumeEvents(now);
  }
  draw(now);
  requestAnimationFrame(frame);
}
requestAnimationFrame(frame);

function nameOf(id: number) {
  return roster.get(id)?.name ?? `#${id}`;
}

function consumeEvents(now: number) {
  const v = pred ?? replay;
  if (!v) return;
  for (const e of v.events) {
    if (e.kind === EV_SHOT) {
      tracers.push({ x1: e.from.x, y1: e.from.y, x2: e.to.x, y2: e.to.y, team: roster.get(e.a)?.team ?? 0, until: now + 120 });
    } else if (e.kind === EV_KILL) {
      feed.push({ text: `${nameOf(e.a)}  >  ${nameOf(e.b)}`, until: now + 4000 });
    }
  }
  v.events = [];
  tracers = tracers.filter((t) => t.until > now);
  feed = feed.filter((f) => f.until > now).slice(-5);
}

// --- rendering ------------------------------------------------------------

function drawPlayer(x: number, y: number, aim: number, team: number, hp: number, name: string, self: boolean, alive: boolean) {
  const r = PLAYER_RADIUS * scale;
  ctx.globalAlpha = alive ? 1 : 0.25;
  ctx.fillStyle = TEAM_COLORS[team];
  ctx.beginPath();
  ctx.arc(sx(x), sy(y), r, 0, Math.PI * 2);
  ctx.fill();
  if (self) {
    ctx.strokeStyle = "#ffffff";
    ctx.lineWidth = 2 * devicePixelRatio;
    ctx.stroke();
  }
  const a = angleFromAim(aim);
  ctx.strokeStyle = "#e6edf3";
  ctx.lineWidth = 3 * devicePixelRatio;
  ctx.beginPath();
  ctx.moveTo(sx(x), sy(y));
  ctx.lineTo(sx(x) + Math.cos(a) * r * 1.6, sy(y) + Math.sin(a) * r * 1.6);
  ctx.stroke();
  if (alive) {
    const w = r * 2;
    ctx.fillStyle = "#21262d";
    ctx.fillRect(sx(x) - r, sy(y) - r - 10 * devicePixelRatio, w, 4 * devicePixelRatio);
    ctx.fillStyle = hp > 40 ? "#3fb950" : "#f85149";
    ctx.fillRect(sx(x) - r, sy(y) - r - 10 * devicePixelRatio, (w * hp) / MAX_HP, 4 * devicePixelRatio);
  }
  ctx.fillStyle = "#8b949e";
  ctx.font = `${11 * devicePixelRatio}px system-ui`;
  ctx.textAlign = "center";
  ctx.fillText(name, sx(x), sy(y) + r + 14 * devicePixelRatio);
  ctx.globalAlpha = 1;
}

function draw(now: number) {
  ctx.fillStyle = "#0d1117";
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  const v = pred ?? replay;
  if (!v) return;
  const a = v.arena;
  ctx.fillStyle = "#11161d";
  ctx.fillRect(sx(0), sy(0), a.width * scale, a.height * scale);
  ctx.strokeStyle = "#30363d";
  ctx.lineWidth = 2;
  ctx.strokeRect(sx(0), sy(0), a.width * scale, a.height * scale);
  ctx.fillStyle = "#30363d";
  for (const w of a.walls) ctx.fillRect(sx(w.x), sy(w.y), w.w * scale, w.h * scale);

  const snap = v.latest;
  if (!snap) return;
  const rt = v.renderTime();
  for (const e of snap.entities) {
    if (pred && e.id === pred.self) continue;
    const ip = v.interpolated(e.id, rt);
    if (!ip) continue;
    drawPlayer(ip.pos.x, ip.pos.y, e.aim, e.team, e.hp, nameOf(e.id), false, ip.alive);
  }
  const me = pred ? snap.entities.find((e) => e.id === pred!.self) : undefined;
  if (pred && me) {
    const m = mouseWorld();
    const aim = aimFromAngle(Math.atan2(m.y - pred.pos.y, m.x - pred.pos.x));
    drawPlayer(pred.pos.x + pred.smoothing.x, pred.pos.y + pred.smoothing.y, aim, me.team, me.hp, nameOf(me.id), true, pred.alive);
  }

  for (const t of tracers) {
    ctx.strokeStyle = TEAM_COLORS[t.team];
    ctx.globalAlpha = Math.max(0, (t.until - now) / 120);
    ctx.lineWidth = 2 * devicePixelRatio;
    ctx.beginPath();
    ctx.moveTo(sx(t.x1), sy(t.y1));
    ctx.lineTo(sx(t.x2), sy(t.y2));
    ctx.stroke();
  }
  ctx.globalAlpha = 1;

  // HUD
  const dpr = devicePixelRatio;
  ctx.font = `bold ${18 * dpr}px system-ui`;
  ctx.textAlign = "center";
  ctx.fillStyle = TEAM_COLORS[0];
  ctx.fillText(String(snap.score[0]), canvas.width / 2 - 60 * dpr, 24 * dpr);
  ctx.fillStyle = "#e6edf3";
  ctx.fillText(clock(snap.ticksLeft), canvas.width / 2, 24 * dpr);
  ctx.fillStyle = TEAM_COLORS[1];
  ctx.fillText(String(snap.score[1]), canvas.width / 2 + 60 * dpr, 24 * dpr);

  ctx.font = `${12 * dpr}px system-ui`;
  ctx.textAlign = "right";
  feed.forEach((f, i) => {
    ctx.fillStyle = "#e6edf3";
    ctx.fillText(f.text, canvas.width - 12 * dpr, (24 + i * 16) * dpr);
  });

  if (!pred) {
    if (replay) drawReplayHud(replay);
    return;
  }
  ctx.textAlign = "left";
  ctx.fillStyle = "#8b949e";
  const stats = [
    `rtt ${rtt.toFixed(0)} ms`,
    `interp ${((pred.interpDelay / TICK_RATE) * 1000).toFixed(0)} ms`,
    `pending ${pred.pendingCount}`,
    `snap ${pred.lastSnapshotBytes} B`,
    `mispredict ${pred.mispredictions}`,
  ];
  if (me) {
    ctx.fillStyle = "#e6edf3";
    ctx.fillText(`[1-3] ${WEAPONS[weaponOf(me.flags)] ?? "?"}`, 12 * dpr, canvas.height - 30 * dpr);
    ctx.fillStyle = "#8b949e";
  }
  ctx.fillText(stats.join("   "), 12 * dpr, canvas.height - 10 * dpr);
  if (watching) {
    ctx.textAlign = "left";
    ctx.fillStyle = "#e6edf3";
    ctx.fillText("SPECTATING (3 s behind live)", 12 * dpr, 24 * dpr);
  }
  if (me && (me.flags & FLAG_ALIVE) === 0) {
    ctx.textAlign = "center";
    ctx.font = `bold ${22 * dpr}px system-ui`;
    ctx.fillStyle = "#f85149";
    ctx.fillText("Respawning...", canvas.width / 2, canvas.height / 2);
  }
}
