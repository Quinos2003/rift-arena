// Mirror of server/internal/core/domain/wire. protocol.test.ts decodes bytes
// produced by the Go codec (wire_golden.json) to keep both sides in step.
import type { Arena } from "./sim";

export const VERSION = 5;
export const MSG_HELLO = 0x01;
export const MSG_WELCOME = 0x02;
export const MSG_INPUT = 0x03;
export const MSG_SNAPSHOT = 0x04;
export const MSG_QUEUE = 0x05;
export const MSG_MATCH_END = 0x06;
export const MSG_PING = 0x07;
export const MSG_PONG = 0x08;
export const MSG_ACCOUNT = 0x09;
export const MSG_REJECT = 0x0a;
export const MSG_SPECTATE = 0x0b;

export const REJECT_VERSION = 1;
export const REJECT_AUTH = 2;
export const REJECT_RATE_LIMITED = 3;
export const REJECT_FULL = 4;
export const REJECT_INTERNAL = 5;
export const REJECT_LOCKED = 6;
export const REJECT_NO_MATCH = 7;
/** Welcome player id of a spectator; real players start at 1. */
export const SPECTATOR_ID = 0;
export const MAX_INPUTS_PER_PACKET = 32;

export const FLAG_ALIVE = 1;
// Held weapon id lives in EntityState flags bits 1-2.
export function weaponOf(flags: number): number {
  return (flags >> 1) & 3;
}
export const EV_SHOT = 1;
export const EV_KILL = 2;

export interface Input {
  s: number; // seq
  b: number; // buttons
  a: number; // aim
  v: number; // view tick
  f: number; // view fraction /256
}

export interface EntityState {
  id: number;
  team: number;
  x: number;
  y: number;
  aim: number;
  hp: number;
  flags: number;
  kills: number;
  deaths: number;
}

export interface Snapshot {
  tick: number;
  score: [number, number];
  ticksLeft: number;
  entities: EntityState[];
}

export interface GameEvent {
  kind: number;
  a: number;
  b: number;
  from: { x: number; y: number };
  to: { x: number; y: number };
}

export interface SnapshotMsg {
  baseTick: number;
  lastInputSeq: number;
  snap: Snapshot;
  events: GameEvent[];
}

export interface RosterEntry {
  id: number;
  team: number;
  name: string;
}

export interface Welcome {
  playerId: number;
  team: number;
  tick: number;
  tickRate: number;
  snapRate: number;
  arena: Arena;
  roster: RosterEntry[];
  /** Seq to continue from: 1 for a new match, later when rejoining. */
  nextSeq: number;
}

export interface Queue {
  waiting: number;
  needed: number;
  window: number;
}

export interface MatchEnd {
  winner: number;
  score: [number, number];
  ratingBefore: number;
  ratingAfter: number;
  rd: number;
}

export class ErrMissingBase extends Error {
  constructor() {
    super("wire: delta base snapshot not available");
  }
}

const enc = new TextEncoder();
const dec = new TextDecoder();

export class Writer {
  private buf = new Uint8Array(64);
  private n = 0;

  private grow(k: number) {
    if (this.n + k <= this.buf.length) return;
    const b = new Uint8Array(Math.max(this.buf.length * 2, this.n + k));
    b.set(this.buf.subarray(0, this.n));
    this.buf = b;
  }
  u8(v: number) {
    this.grow(1);
    this.buf[this.n++] = v & 0xff;
  }
  u16(v: number) {
    this.u8(v);
    this.u8(v >>> 8);
  }
  u32(v: number) {
    this.u16(v & 0xffff);
    this.u16(Math.floor(v / 65536) & 0xffff);
  }
  /** Unsigned LEB128, valid for 0 <= v < 2^53. */
  uv(v: number) {
    while (v >= 0x80) {
      this.u8((v % 128) | 0x80);
      v = Math.floor(v / 128);
    }
    this.u8(v);
  }
  /** Zig-zag signed varint, matching Go's binary.AppendVarint. */
  zz(v: number) {
    this.uv(v >= 0 ? v * 2 : -v * 2 - 1);
  }
  str(s: string) {
    const b = enc.encode(s);
    this.uv(b.length);
    this.grow(b.length);
    this.buf.set(b, this.n);
    this.n += b.length;
  }
  bytes(): Uint8Array {
    return this.buf.slice(0, this.n);
  }
}

export class Reader {
  private i = 0;
  constructor(private b: Uint8Array) {}

  private need(k: number) {
    if (this.i + k > this.b.length) throw new Error("wire: message truncated");
  }
  u8(): number {
    this.need(1);
    return this.b[this.i++];
  }
  u16(): number {
    return this.u8() | (this.u8() << 8);
  }
  u32(): number {
    return this.u16() + this.u16() * 65536;
  }
  uv(): number {
    let v = 0;
    let mul = 1;
    for (let k = 0; k < 10; k++) {
      const c = this.u8();
      v += (c & 0x7f) * mul;
      if (c < 0x80) return v;
      mul *= 128;
    }
    throw new Error("wire: varint overflow");
  }
  zz(): number {
    const u = this.uv();
    return u % 2 === 0 ? u / 2 : -(u + 1) / 2;
  }
  blob(max: number): Uint8Array {
    const n = this.uv();
    if (n > max) throw new Error("wire: blob too long");
    this.need(n);
    const b = this.b.subarray(this.i, this.i + n);
    this.i += n;
    return b;
  }
  str(max: number): string {
    const n = this.uv();
    if (n > max) throw new Error("wire: string too long");
    this.need(n);
    const s = dec.decode(this.b.subarray(this.i, this.i + n));
    this.i += n;
    return s;
  }
}

function expect(r: Reader, t: number) {
  const got = r.u8();
  if (got !== t) throw new Error(`wire: unexpected message type 0x${got.toString(16)}`);
}

export function msgType(b: Uint8Array): number {
  return b.length ? b[0] : 0;
}

/** An empty accountId asks the server to register a new account. */
export function encodeHello(name: string, accountId: string, secret: string): Uint8Array {
  const w = new Writer();
  w.u8(MSG_HELLO);
  w.u8(VERSION);
  w.str(name);
  w.str(accountId);
  w.str(secret);
  return w.bytes();
}

/** Asks to watch a live match; an empty matchId picks any live match. */
export function encodeSpectate(matchId: string): Uint8Array {
  const w = new Writer();
  w.u8(MSG_SPECTATE);
  w.u8(VERSION);
  w.str(matchId);
  return w.bytes();
}

export interface Account {
  accountId: string;
  /** Only set right after registration; store it, it is never sent again. */
  secret: string;
  rating: number;
  rd: number;
  games: number;
}

export function decodeAccount(b: Uint8Array): Account {
  const r = new Reader(b);
  expect(r, MSG_ACCOUNT);
  return { accountId: r.str(32), secret: r.str(64), rating: r.zz(), rd: r.u16(), games: r.uv() };
}

export function decodeWelcome(b: Uint8Array): Welcome {
  const r = new Reader(b);
  expect(r, MSG_WELCOME);
  const playerId = r.u16();
  const team = r.u8();
  const tick = r.u32();
  const tickRate = r.u8();
  const snapRate = r.u8();
  const arena: Arena = { id: r.str(32), width: r.uv(), height: r.uv(), walls: [] };
  const nw = r.uv();
  for (let i = 0; i < nw; i++) arena.walls.push({ x: r.zz(), y: r.zz(), w: r.zz(), h: r.zz() });
  const roster: RosterEntry[] = [];
  const nr = r.uv();
  for (let i = 0; i < nr; i++) roster.push({ id: r.u16(), team: r.u8(), name: r.str(32) });
  return { playerId, team, tick, tickRate, snapRate, arena, roster, nextSeq: r.u32() };
}

export function encodeInput(ackTick: number, inputs: Input[]): Uint8Array {
  const w = new Writer();
  w.u8(MSG_INPUT);
  w.u32(ackTick);
  w.u32(inputs.length ? inputs[0].s : 0);
  w.u8(inputs.length);
  for (const i of inputs) {
    w.u8(i.b);
    w.u16(i.a);
    w.u32(i.v);
    w.u8(i.f);
  }
  return w.bytes();
}

export function decodeQueue(b: Uint8Array): Queue {
  const r = new Reader(b);
  expect(r, MSG_QUEUE);
  return { waiting: r.u16(), needed: r.u16(), window: r.u16() };
}

export function decodeMatchEnd(b: Uint8Array): MatchEnd {
  const r = new Reader(b);
  expect(r, MSG_MATCH_END);
  const w = r.u8();
  return {
    winner: w > 127 ? w - 256 : w,
    score: [r.u16(), r.u16()],
    ratingBefore: r.zz(),
    ratingAfter: r.zz(),
    rd: r.u16(),
  };
}

export function encodePing(t: number): Uint8Array {
  const w = new Writer();
  w.u8(MSG_PING);
  w.u32(t >>> 0);
  return w.bytes();
}

export function decodeTimestamp(b: Uint8Array): number {
  const r = new Reader(b);
  r.u8();
  return r.u32();
}

const F_X = 1 << 0;
const F_Y = 1 << 1;
const F_AIM = 1 << 2;
const F_HP = 1 << 3;
const F_FLAGS = 1 << 4;
const F_KILLS = 1 << 5;
const F_DEATHS = 1 << 6;
const F_NEW = 1 << 7;

/** Decode a snapshot, resolving a delta base through lookup. */
export function decodeSnapshot(b: Uint8Array, lookup: (tick: number) => Snapshot | undefined): SnapshotMsg {
  const r = new Reader(b);
  expect(r, MSG_SNAPSHOT);
  const tick = r.u32();
  const baseTick = r.u32();
  const lastInputSeq = r.u32();
  const snap: Snapshot = { tick, score: [r.uv(), r.uv()], ticksLeft: r.uv(), entities: [] };
  const ents = new Map<number, EntityState>();
  if (baseTick !== 0) {
    const base = lookup(baseTick);
    if (!base || base.tick !== baseTick) throw new ErrMissingBase();
    for (const e of base.entities) ents.set(e.id, { ...e });
  }
  const n = r.uv();
  for (let i = 0; i < n; i++) {
    const id = r.uv();
    const mask = r.u8();
    let e = ents.get(id);
    if (mask & F_NEW) {
      e = { id, team: r.u8(), x: 0, y: 0, aim: 0, hp: 0, flags: 0, kills: 0, deaths: 0 };
    } else if (!e) {
      throw new Error("wire: delta for unknown entity");
    }
    if (mask & F_X) e.x += r.zz();
    if (mask & F_Y) e.y += r.zz();
    if (mask & F_AIM) e.aim = r.u16();
    if (mask & F_HP) e.hp = r.u8();
    if (mask & F_FLAGS) e.flags = r.u8();
    if (mask & F_KILLS) e.kills = r.uv();
    if (mask & F_DEATHS) e.deaths = r.uv();
    ents.set(id, e);
  }
  const removed = r.uv();
  for (let i = 0; i < removed; i++) ents.delete(r.uv());
  const events: GameEvent[] = [];
  const ne = r.uv();
  for (let i = 0; i < ne; i++) {
    const ev: GameEvent = { kind: r.u8(), a: r.uv(), b: r.uv(), from: { x: 0, y: 0 }, to: { x: 0, y: 0 } };
    if (ev.kind === EV_SHOT) {
      ev.from = { x: r.zz(), y: r.zz() };
      ev.to = { x: r.zz(), y: r.zz() };
    }
    events.push(ev);
  }
  snap.entities = [...ents.values()].sort((a, b) => a.id - b.id);
  return { baseTick, lastInputSeq, snap, events };
}

export interface Reject {
  code: number;
  retryAfter: number;
}

export function decodeReject(b: Uint8Array): Reject {
  const r = new Reader(b);
  expect(r, MSG_REJECT);
  return { code: r.u8(), retryAfter: r.u32() };
}

/** Fixed user-facing text per reject code; the server never sends text. */
export function rejectMessage(r: Reject): string {
  switch (r.code) {
    case REJECT_VERSION:
      return "This client is out of date. Reload the page.";
    case REJECT_AUTH:
      return "Your saved account was not accepted. A new one will be created next time.";
    case REJECT_RATE_LIMITED:
      return `Too many new accounts from this network. Try again in ${Math.ceil(r.retryAfter / 60)} min.`;
    case REJECT_LOCKED:
      return `You left a match early. Matchmaking reopens in ${Math.max(1, Math.ceil(r.retryAfter / 60))} min.`;
    case REJECT_FULL:
      return "The server is full. Try again later.";
    case REJECT_NO_MATCH:
      return "No live match to watch right now.";
    default:
      return "Something went wrong on the server. Try again.";
  }
}

// Replay streams, mirroring server/internal/core/domain/wire/replaystream.go:
// "RIFTRPL1" | blob Welcome | u8 frameEvery | uv n | n x blob Snapshot.
const REPLAY_MAGIC = "RIFTRPL1";
export const MAX_REPLAY_FRAMES = 40_000;
const MAX_REPLAY_FRAME_BYTES = 16 << 10;

export interface ReplayStream {
  welcome: Welcome;
  frameEvery: number;
  /** Decoded frames in order; each was a delta against the one before. */
  frames: SnapshotMsg[];
}

export function decodeReplayStream(b: Uint8Array): ReplayStream {
  if (b.length < REPLAY_MAGIC.length || dec.decode(b.subarray(0, REPLAY_MAGIC.length)) !== REPLAY_MAGIC) {
    throw new Error("wire: not a replay stream");
  }
  const r = new Reader(b.subarray(REPLAY_MAGIC.length));
  const welcome = decodeWelcome(r.blob(64 << 10));
  const frameEvery = r.u8();
  const n = r.uv();
  if (n > MAX_REPLAY_FRAMES) throw new Error("wire: too many replay frames");
  const frames: SnapshotMsg[] = [];
  let prev: Snapshot | undefined;
  for (let i = 0; i < n; i++) {
    const m = decodeSnapshot(r.blob(MAX_REPLAY_FRAME_BYTES), (t) => (prev && prev.tick === t ? prev : undefined));
    frames.push(m);
    prev = m.snap;
  }
  return { welcome, frameEvery, frames };
}
