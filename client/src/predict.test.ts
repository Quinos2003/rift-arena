import { describe, expect, it } from "vitest";
import { Predictor } from "./predict";
import { encodeSnapshotForTest } from "./testutil";
import type { Input, Welcome } from "./protocol";
import { BTN_DOWN, BTN_LEFT, BTN_RIGHT, BTN_UP, move } from "./sim";
import type { Arena, Vec } from "./sim";

const arena: Arena = {
  id: "t",
  width: 2000 * 16,
  height: 1200 * 16,
  walls: [{ x: 900 * 16, y: 500 * 16, w: 200 * 16, h: 200 * 16 }],
};

function welcome(): Welcome {
  return { playerId: 1, team: 0, tick: 0, tickRate: 60, snapRate: 30, arena, roster: [], nextSeq: 1 };
}

// A tiny authoritative server for one player: applies each input exactly
// once, in order, and replies with snapshots through a delayed pipe.
class FakeServer {
  tick = 0;
  pos: Vec = { x: 300 * 16, y: 600 * 16 };
  lastSeq = 0;
  queue: Input[] = [];
  receive(inputs: Input[]) {
    for (const i of inputs) if (i.s > this.lastSeq + this.queue.length) this.queue.push(i);
  }
  step() {
    this.tick++;
    const i = this.queue.shift();
    if (i) {
      this.pos = move(arena, this.pos, i.b);
      this.lastSeq = i.s;
    }
  }
  snapshot(): Uint8Array {
    return encodeSnapshotForTest(this.tick, this.lastSeq, { id: 1, team: 0, x: this.pos.x, y: this.pos.y, aim: 0, hp: 100, flags: 1, kills: 0, deaths: 0 });
  }
}

describe("prediction and reconciliation", () => {
  it("stays exact under 100 ms RTT with jitter and loss", () => {
    const p = new Predictor(welcome());
    const srv = new FakeServer();
    let rng = 12345;
    const rand = () => (rng = (rng * 1103515245 + 12345) % 2 ** 31) / 2 ** 31;
    const buttons = [0, BTN_UP, BTN_DOWN, BTN_LEFT, BTN_RIGHT, BTN_UP | BTN_RIGHT, BTN_DOWN | BTN_LEFT];
    type Packet = { at: number; data: Uint8Array | Input[] };
    let up: Packet[] = [];
    let down: Packet[] = [];
    let held = 0;
    const oneWay = () => 3 + Math.floor(rand() * 2); // ticks
    down.push({ at: 0, data: srv.snapshot() });
    for (let t = 0; t < 3000; t++) {
      for (const pk of down.filter((x) => x.at <= t)) p.handleSnapshot(pk.data as Uint8Array, t * 16.67);
      down = down.filter((x) => x.at > t);
      if (p.latest) {
        if (t % 25 === 0) held = buttons[Math.floor(rand() * buttons.length)];
        p.step(held, 0);
        if (rand() > 0.05) {
          // the packet carries every pending input; read it back from the predictor
          up.push({ at: t + oneWay(), data: (p as unknown as { pending: Input[] }).pending.slice() });
        }
      }
      for (const pk of up.filter((x) => x.at <= t)) srv.receive(pk.data as Input[]);
      up = up.filter((x) => x.at > t);
      srv.step();
      if (t % 2 === 0 && rand() > 0.05) down.push({ at: t + oneWay(), data: srv.snapshot() });
    }
    expect(p.mispredictions).toBe(0);
    // Drain and settle: after all inputs are acked, prediction equals server.
    for (let t = 3000; t < 3100; t++) {
      for (const pk of up.filter((x) => x.at <= t)) srv.receive(pk.data as Input[]);
      up = up.filter((x) => x.at > t);
      srv.step();
      p.handleSnapshot(srv.snapshot(), t * 16.67);
    }
    expect(p.pos).toEqual(srv.pos);
    expect(p.pendingCount).toBe(0);
  });

  it("resumes the server's seq after a rejoin", () => {
    const p = new Predictor({ ...welcome(), nextSeq: 41 });
    expect(p.step(0, 0).s).toBe(41);
    expect(p.step(0, 0).s).toBe(42);
  });

  it("interpolates remote entities between snapshots", () => {
    const p = new Predictor(welcome());
    const ent = (x: number) => ({ id: 2, team: 1, x, y: 0, aim: 0, hp: 100, flags: 1, kills: 0, deaths: 0 });
    p.handleSnapshot(encodeSnapshotForTest(10, 0, ent(1000)), 0);
    p.handleSnapshot(encodeSnapshotForTest(12, 0, ent(2000)), 33);
    expect(p.interpolated(2, 11)?.pos.x).toBe(1500);
    expect(p.interpolated(2, 11)?.alive).toBe(true);
    expect(p.interpolated(2, 30)?.pos.x).toBe(2000);
  });
});
