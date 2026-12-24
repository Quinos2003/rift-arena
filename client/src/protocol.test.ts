import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  decodeAccount,
  decodeMatchEnd,
  decodeReject,
  decodeSnapshot,
  decodeWelcome,
  encodeHello,
  encodeInput,
  encodeSpectate,
  ErrMissingBase,
  Reader,
  Writer,
} from "./protocol";
import type { Input, Snapshot } from "./protocol";

const g = JSON.parse(
  readFileSync(new URL("../../server/internal/core/domain/wire/testdata/wire_golden.json", import.meta.url), "utf8"),
);

const hex = (s: string) => Uint8Array.from(s.match(/../g)!.map((h) => parseInt(h, 16)));
const toHex = (b: Uint8Array) => [...b].map((x) => x.toString(16).padStart(2, "0")).join("");

describe("wire protocol against Go golden bytes", () => {
  it("decodes a full snapshot", () => {
    const m = decodeSnapshot(hex(g.fullHex), () => undefined);
    expect(m.baseTick).toBe(0);
    expect(m.snap).toEqual(g.base);
  });

  it("decodes a delta snapshot against its base", () => {
    const base: Snapshot = g.base;
    const m = decodeSnapshot(hex(g.deltaHex), (t) => (t === base.tick ? base : undefined));
    expect(m.baseTick).toBe(base.tick);
    expect(m.lastInputSeq).toBe(g.lastSeq);
    expect(m.snap).toEqual(g.cur);
    expect(m.events).toEqual(g.events);
  });

  it("rejects a delta whose base is missing", () => {
    expect(() => decodeSnapshot(hex(g.deltaHex), () => undefined)).toThrow(ErrMissingBase);
  });

  it("encodes inputs and hello byte-identically", () => {
    const inputs: Input[] = g.input.Inputs;
    expect(toHex(encodeInput(g.input.AckTick, inputs))).toBe(g.inputHex);
    expect(toHex(encodeHello(g.hello.Name, g.hello.AccountID, g.hello.Secret))).toBe(g.helloHex);
    expect(toHex(encodeSpectate(g.spectate.MatchID))).toBe(g.spectateHex);
  });

  it("decodes welcome and match end", () => {
    const w = decodeWelcome(hex(g.welcomeHex));
    expect(w.playerId).toBe(2);
    expect(w.nextSeq).toBe(77);
    expect(w.arena.id).toBe("foundry");
    expect(w.arena.walls.length).toBeGreaterThan(0);
    expect(w.roster.map((r) => r.name)).toEqual(["a", "b"]);
    expect(decodeAccount(hex(g.accountHex))).toEqual({
      accountId: g.account.AccountID,
      secret: g.account.Secret,
      rating: g.account.Rating,
      rd: g.account.RD,
      games: g.account.Games,
    });
    expect(decodeReject(hex(g.rejectHex))).toEqual({ code: g.reject.Code, retryAfter: g.reject.RetryAfter });
    const m = decodeMatchEnd(hex(g.matchEndHex));
    expect(m).toEqual({
      winner: g.matchEnd.Winner,
      score: g.matchEnd.Score,
      ratingBefore: g.matchEnd.RatingBefore,
      ratingAfter: g.matchEnd.RatingAfter,
      rd: g.matchEnd.RD,
    });
  });

  it("round-trips varints across the full uint32 and int32 range", () => {
    const vals = [0, 1, 127, 128, 300, 2 ** 31 - 1, 2 ** 31, 2 ** 32 - 1];
    const w = new Writer();
    vals.forEach((v) => {
      w.uv(v);
      w.zz(v - 2 ** 31);
      w.u32(v);
    });
    const r = new Reader(w.bytes());
    vals.forEach((v) => {
      expect(r.uv()).toBe(v);
      expect(r.zz()).toBe(v - 2 ** 31);
      expect(r.u32()).toBe(v);
    });
  });
});
