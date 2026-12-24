import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { decodeReplayStream, EV_KILL, FLAG_ALIVE } from "./protocol";
import type { ReplayStream, Snapshot, SnapshotMsg } from "./protocol";
import { ReplayPlayer } from "./replay";

const g = JSON.parse(
  readFileSync(new URL("../../server/internal/core/domain/wire/testdata/wire_golden.json", import.meta.url), "utf8"),
);
const hex = (s: string) => Uint8Array.from(s.match(/../g)!.map((h) => parseInt(h, 16)));

describe("replay stream", () => {
  it("decodes the Go golden stream, chaining deltas frame to frame", () => {
    const s = decodeReplayStream(hex(g.replayHex));
    expect(s.frameEvery).toBe(2);
    expect(s.welcome.arena.id).toBe("foundry");
    expect(s.frames.map((f) => f.snap)).toEqual([g.base, g.cur]);
    expect(s.frames[1].events).toEqual(g.events);
  });

  it("rejects other data and truncated streams", () => {
    expect(() => decodeReplayStream(new TextEncoder().encode("RIFTRPL9 nope"))).toThrow();
    const full = hex(g.replayHex);
    for (const cut of [8, 20, full.length - 1]) {
      expect(() => decodeReplayStream(full.subarray(0, cut))).toThrow();
    }
  });
});

function frame(tick: number, x: number, alive = true, kill = false): SnapshotMsg {
  const snap: Snapshot = {
    tick,
    score: [0, 0],
    ticksLeft: 0,
    entities: [{ id: 1, team: 0, x, y: 0, aim: 0, hp: 100, flags: alive ? FLAG_ALIVE : 0, kills: 0, deaths: 0 }],
  };
  const events = kill ? [{ kind: EV_KILL, a: 2, b: 1, from: { x: 0, y: 0 }, to: { x: 0, y: 0 } }] : [];
  return { baseTick: 0, lastInputSeq: 0, snap, events };
}

function stream(frames: SnapshotMsg[]): ReplayStream {
  const welcome = { playerId: 0, team: 0, tick: 0, tickRate: 60, snapRate: 30, arena: { id: "open", width: 1, height: 1, walls: [] }, roster: [], nextSeq: 0 };
  return { welcome, frameEvery: 2, frames };
}

describe("ReplayPlayer", () => {
  const frames = [frame(2, 0), frame(4, 32), frame(6, 64, true, true), frame(8, 9999, false), frame(10, 50)];

  it("interpolates between frames and does not slide across a respawn", () => {
    const p = new ReplayPlayer(stream(frames));
    expect(p.interpolated(1, 3)!.pos.x).toBe(16);
    expect(p.interpolated(1, 5)!.pos.x).toBe(48);
    expect(p.interpolated(1, 7)!.pos.x).toBe(64); // alive -> dead: hold
    expect(p.interpolated(1, 9)).toEqual({ pos: { x: 9999, y: 0 }, alive: false });
    expect(p.interpolated(2, 3)).toBeUndefined();
  });

  it("plays at the chosen speed, pauses, and stops at the end", () => {
    const p = new ReplayPlayer(stream(frames));
    p.advance(1 / 60);
    expect(p.time).toBeCloseTo(3);
    p.faster();
    p.advance(1 / 60);
    expect(p.time).toBeCloseTo(5);
    p.togglePlay();
    p.advance(1);
    expect(p.time).toBeCloseTo(5);
    p.togglePlay();
    p.advance(10);
    expect(p.time).toBe(10);
    expect(p.ended && !p.playing).toBe(true);
    p.togglePlay(); // play again from the start
    expect(p.time).toBe(2);
    expect(p.playing).toBe(true);
  });

  it("emits events when playback crosses their frame, and not on seek", () => {
    const p = new ReplayPlayer(stream(frames));
    p.advance(2 / 60); // 2 -> 4
    expect(p.events).toEqual([]);
    p.advance(2 / 60); // 4 -> 6
    expect(p.events.length).toBe(1);
    p.events = [];
    p.seek(2);
    p.seek(9);
    expect(p.events).toEqual([]);
    expect(p.latest.tick).toBe(8);
    p.seek(-50);
    expect(p.time).toBe(2);
    p.seek(1e9);
    expect(p.time).toBe(10);
  });
});
