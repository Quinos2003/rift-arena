// Replay viewer: plays a server-rendered replay stream with pause, speed and
// seek. It exposes the same view surface the renderer uses for live play
// (arena, latest, renderTime, interpolated), so drawing code is shared.
import { FLAG_ALIVE } from "./protocol";
import type { GameEvent, ReplayStream, RosterEntry, Snapshot } from "./protocol";
import { TICK_RATE } from "./sim";
import type { Arena, Vec } from "./sim";

export const SPEEDS = [0.25, 0.5, 1, 2, 4];

export class ReplayPlayer {
  readonly self = 0;
  readonly arena: Arena;
  readonly roster: RosterEntry[];
  readonly firstTick: number;
  readonly lastTick: number;

  /** Current playback position in ticks (fractional). */
  time: number;
  playing = true;
  speedIndex = SPEEDS.indexOf(1);
  /** Events crossed by the last advance or seek; the caller drains them. */
  events: GameEvent[] = [];

  private snaps: Snapshot[];
  private frameEvents: GameEvent[][];

  constructor(s: ReplayStream) {
    if (s.frames.length === 0) throw new Error("replay: no frames");
    this.arena = s.welcome.arena;
    this.roster = s.welcome.roster;
    this.snaps = s.frames.map((f) => f.snap);
    this.frameEvents = s.frames.map((f) => f.events);
    this.firstTick = this.snaps[0].tick;
    this.lastTick = this.snaps[this.snaps.length - 1].tick;
    this.time = this.firstTick;
  }

  get speed(): number {
    return SPEEDS[this.speedIndex];
  }

  get ended(): boolean {
    return this.time >= this.lastTick;
  }

  /** Index of the last frame at or before tick t (binary search). */
  private frameAt(t: number): number {
    let lo = 0;
    let hi = this.snaps.length - 1;
    if (t <= this.snaps[0].tick) return 0;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (this.snaps[mid].tick <= t) lo = mid;
      else hi = mid - 1;
    }
    return lo;
  }

  /** The frame on screen: the newest one not after the playback time. */
  get latest(): Snapshot {
    return this.snaps[this.frameAt(this.time)];
  }

  renderTime(): number {
    return this.time;
  }

  advance(dtSeconds: number) {
    if (!this.playing) return;
    const from = this.time;
    this.time = Math.min(this.lastTick, this.time + dtSeconds * TICK_RATE * this.speed);
    this.collectEvents(from, this.time);
    if (this.ended) this.playing = false;
  }

  /** Jump to tick t; events in between are skipped, not replayed. */
  seek(t: number) {
    this.time = Math.max(this.firstTick, Math.min(this.lastTick, t));
    this.events = [];
  }

  togglePlay() {
    if (this.ended) this.seek(this.firstTick);
    this.playing = !this.playing;
  }

  faster() {
    this.speedIndex = Math.min(SPEEDS.length - 1, this.speedIndex + 1);
  }

  slower() {
    this.speedIndex = Math.max(0, this.speedIndex - 1);
  }

  private collectEvents(from: number, to: number) {
    // Frame i's events happened in (tick[i-1], tick[i]]; show them when the
    // playback time crosses tick[i].
    for (let i = this.frameAt(from) + 1; i < this.snaps.length && this.snaps[i].tick <= to; i++) {
      this.events.push(...this.frameEvents[i]);
    }
  }

  interpolated(id: number, t: number): { pos: Vec; alive: boolean } | undefined {
    const i = this.frameAt(t);
    const a = this.snaps[i].entities.find((e) => e.id === id);
    if (!a) return undefined;
    const alive = (a.flags & FLAG_ALIVE) !== 0;
    const next = this.snaps[i + 1];
    const b = next?.entities.find((e) => e.id === id);
    if (!next || !b || t <= this.snaps[i].tick) return { pos: { x: a.x, y: a.y }, alive };
    const f = (t - this.snaps[i].tick) / (next.tick - this.snaps[i].tick);
    // A respawn is a teleport; do not slide across the map.
    if ((b.flags & FLAG_ALIVE) !== 0 !== alive) return { pos: { x: a.x, y: a.y }, alive };
    return { pos: { x: Math.round(a.x + (b.x - a.x) * f), y: Math.round(a.y + (b.y - a.y) * f) }, alive };
  }
}
