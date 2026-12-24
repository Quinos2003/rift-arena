// Client netcode: prediction, reconciliation and interpolation. Mirrors
// server/internal/core/service/predict (the Go reference client).
import { decodeSnapshot, encodeInput, ErrMissingBase, FLAG_ALIVE, MAX_INPUTS_PER_PACKET } from "./protocol";
import type { GameEvent, Input, Snapshot, Welcome } from "./protocol";
import { move, TICK_RATE } from "./sim";
import type { Arena, Vec } from "./sim";

const BUFFER = 64;
const MIN_INTERP = 4; // ticks
const MAX_INTERP = 12;
const MAX_CLOCK_LEAD = 12;

export class Predictor {
  readonly self: number;
  readonly team: number;
  readonly arena: Arena;

  pos: Vec = { x: 0, y: 0 };
  alive = false;
  /** Visual-only offset that eases out after a correction. */
  smoothing: Vec = { x: 0, y: 0 };

  private seq = 0;
  private pending: Input[] = [];
  private predAt = new Map<number, Vec>();
  private snaps: (Snapshot | undefined)[] = new Array(BUFFER);
  latest?: Snapshot;
  private ackTick = 0;

  serverTick: number;
  interpDelay = 6;
  private lastArrival = -1;
  private jitter = 0; // EWMA of arrival deviation, in ticks

  mispredictions = 0;
  missingBase = 0;
  lastSnapshotBytes = 0;
  events: GameEvent[] = [];

  constructor(w: Welcome, private snapEvery = Math.max(1, Math.round(w.tickRate / w.snapRate))) {
    this.self = w.playerId;
    this.team = w.team;
    this.arena = w.arena;
    this.serverTick = w.tick;
    // Continue the seq the server expects (a rejoin resumes mid-stream).
    this.seq = Math.max(0, w.nextSeq - 1);
  }

  get pendingCount(): number {
    return this.pending.length;
  }

  advance(dtSeconds: number) {
    this.serverTick += dtSeconds * TICK_RATE;
  }

  renderTime(): number {
    return Math.max(0, this.serverTick - this.interpDelay);
  }

  private lookup = (tick: number) => {
    const s = this.snaps[tick % BUFFER];
    return s && s.tick === tick ? s : undefined;
  };

  /** Handle one snapshot message; nowMs is the local arrival time. */
  handleSnapshot(b: Uint8Array, nowMs: number): boolean {
    let m;
    try {
      m = decodeSnapshot(b, this.lookup);
    } catch (e) {
      if (e instanceof ErrMissingBase) this.missingBase++;
      return false;
    }
    const s = m.snap;
    if (this.latest && s.tick <= this.latest.tick) return false;
    this.lastSnapshotBytes = b.length;
    this.trackJitter(nowMs);
    this.snaps[s.tick % BUFFER] = s;
    this.latest = s;
    this.ackTick = s.tick;
    this.events.push(...m.events);
    if (s.tick > this.serverTick || this.serverTick - s.tick > MAX_CLOCK_LEAD) this.serverTick = s.tick;
    this.reconcile(m.lastInputSeq, s);
    return true;
  }

  private trackJitter(nowMs: number) {
    if (this.lastArrival >= 0) {
      const gapTicks = ((nowMs - this.lastArrival) / 1000) * TICK_RATE;
      const dev = Math.abs(gapTicks - this.snapEvery);
      this.jitter += (dev - this.jitter) * 0.1;
    }
    this.lastArrival = nowMs;
    // Two snapshot periods of buffer plus headroom for jitter.
    const want = 2 * this.snapEvery + 2 * this.jitter + 1;
    this.interpDelay += (Math.min(MAX_INTERP, Math.max(MIN_INTERP, want)) - this.interpDelay) * 0.05;
  }

  private reconcile(lastSeq: number, s: Snapshot) {
    const e = s.entities.find((x) => x.id === this.self);
    if (!e) return;
    const before = { x: this.pos.x, y: this.pos.y };
    const alive = (e.flags & FLAG_ALIVE) !== 0;
    const want = this.predAt.get(lastSeq);
    if (want && alive && (want.x !== e.x || want.y !== e.y)) this.mispredictions++;
    this.pending = this.pending.filter((i) => {
      if (i.s > lastSeq) return true;
      this.predAt.delete(i.s);
      return false;
    });
    this.pos = { x: e.x, y: e.y };
    this.alive = alive;
    for (const i of this.pending) {
      if (this.alive) this.pos = move(this.arena, this.pos, i.b);
      this.predAt.set(i.s, this.pos);
    }
    const dx = before.x - this.pos.x;
    const dy = before.y - this.pos.y;
    // Small corrections are eased; teleports (respawn) snap.
    if (dx * dx + dy * dy < 120 * 16 * (120 * 16)) {
      this.smoothing.x += dx;
      this.smoothing.y += dy;
    } else {
      this.smoothing = { x: 0, y: 0 };
    }
  }

  /** Sample one 60 Hz input, predict it locally and queue it. */
  step(buttons: number, aim: number): Input {
    this.seq++;
    const rt = this.renderTime();
    const vt = Math.floor(rt);
    const input: Input = { s: this.seq, b: buttons, a: aim, v: vt, f: Math.min(255, Math.floor((rt - vt) * 256)) };
    if (this.alive) this.pos = move(this.arena, this.pos, buttons);
    this.predAt.set(input.s, this.pos);
    this.pending.push(input);
    if (this.pending.length > MAX_INPUTS_PER_PACKET) {
      const drop = this.pending.shift()!;
      this.predAt.delete(drop.s);
    }
    return input;
  }

  inputPacket(): Uint8Array {
    return encodeInput(this.ackTick, this.pending);
  }

  /** Decay the visual correction offset; call once per rendered frame. */
  decaySmoothing(dtSeconds: number) {
    const k = Math.exp(-dtSeconds * 15);
    this.smoothing.x *= k;
    this.smoothing.y *= k;
  }

  /** Where entity id is drawn at render time t, and whether it is alive there. */
  interpolated(id: number, t: number): { pos: Vec; alive: boolean } | undefined {
    let before: Snapshot | undefined;
    let after: Snapshot | undefined;
    for (const s of this.snaps) {
      if (!s || !s.entities.some((e) => e.id === id)) continue;
      if (s.tick <= t && (!before || s.tick > before.tick)) before = s;
      if (s.tick >= t && (!after || s.tick < after.tick)) after = s;
    }
    const ent = (s: Snapshot) => s.entities.find((e) => e.id === id)!;
    const alive = (s: Snapshot) => (ent(s).flags & FLAG_ALIVE) !== 0;
    if (!before && !after) return undefined;
    if (!before) return { pos: { x: ent(after!).x, y: ent(after!).y }, alive: alive(after!) };
    if (!after || after.tick === before.tick) return { pos: { x: ent(before).x, y: ent(before).y }, alive: alive(before) };
    const a = ent(before);
    const b = ent(after);
    const f = (t - before.tick) / (after.tick - before.tick);
    return {
      pos: { x: Math.round(a.x + (b.x - a.x) * f), y: Math.round(a.y + (b.y - a.y) * f) },
      alive: alive(before) && alive(after),
    };
  }
}
