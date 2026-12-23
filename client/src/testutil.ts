// Test helper: a minimal full-snapshot encoder (the client never encodes
// snapshots in production; the format is defined by the Go server).
import { MSG_SNAPSHOT, Writer } from "./protocol";
import type { EntityState } from "./protocol";

export function encodeSnapshotForTest(tick: number, lastSeq: number, ...ents: EntityState[]): Uint8Array {
  const w = new Writer();
  w.u8(MSG_SNAPSHOT);
  w.u32(tick);
  w.u32(0);
  w.u32(lastSeq);
  w.uv(0);
  w.uv(0);
  w.uv(0);
  w.uv(ents.length);
  for (const e of ents) {
    w.uv(e.id);
    w.u8(0xff);
    w.u8(e.team);
    w.zz(e.x);
    w.zz(e.y);
    w.u16(e.aim);
    w.u8(e.hp);
    w.u8(e.flags);
    w.uv(e.kills);
    w.uv(e.deaths);
  }
  w.uv(0);
  w.uv(0);
  return w.bytes();
}
