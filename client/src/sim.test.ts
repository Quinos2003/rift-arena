import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { aimFromAngle, btnSelect, move, WEAPONS } from "./sim";
import type { Arena, Vec } from "./sim";

interface Golden {
  arena: Arena;
  cases: { start: Vec; buttons: number[]; want: Vec[] }[];
}

const golden: Golden = JSON.parse(
  readFileSync(new URL("../../server/internal/core/domain/testdata/movement_golden.json", import.meta.url), "utf8"),
);

describe("movement", () => {
  it("matches the Go simulation bit for bit", () => {
    expect(golden.cases.length).toBeGreaterThan(0);
    golden.cases.forEach((c, ci) => {
      let p = c.start;
      c.buttons.forEach((b, i) => {
        p = move(golden.arena, p, b);
        if (p.x !== c.want[i].x || p.y !== c.want[i].y) {
          throw new Error(`case ${ci} step ${i}: got ${JSON.stringify(p)} want ${JSON.stringify(c.want[i])}`);
        }
      });
    });
  });

  it("quantises aim like the server", () => {
    expect(aimFromAngle(0)).toBe(0);
    expect(aimFromAngle(Math.PI)).toBe(32768);
    expect(aimFromAngle(-Math.PI / 2)).toBe(49152);
    expect(aimFromAngle(2 * Math.PI - 1e-9)).toBe(0);
  });
});

describe("weapon selection bits", () => {
  it("match the server layout (bits 5-6, w+1, 0 keeps)", () => {
    expect(WEAPONS.map((_, i) => btnSelect(i))).toEqual([0x20, 0x40, 0x60]);
    expect(WEAPONS.map((_, i) => btnSelect(i)).every((b) => (b & 0x1f) === 0)).toBe(true);
  });
});
