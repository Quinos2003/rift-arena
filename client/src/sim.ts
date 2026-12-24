// Mirror of server/internal/core/domain/movement.go and constants.go.
// Pure integer math so client prediction matches the server bit for bit.
// sim.test.ts checks this against golden vectors produced by the Go code.

export const SUB_PX = 16;
export const TICK_RATE = 60;
export const PLAYER_RADIUS = 20 * SUB_PX;
export const MOVE_SPEED = 4 * SUB_PX;
export const DIAG_SPEED = Math.trunc((MOVE_SPEED * 181) / 256);
export const MAX_HP = 100;
export const SHOT_RANGE = 900 * SUB_PX;

export const BTN_UP = 1 << 0;
export const BTN_DOWN = 1 << 1;
export const BTN_LEFT = 1 << 2;
export const BTN_RIGHT = 1 << 3;
export const BTN_FIRE = 1 << 4;

// Weapons, mirroring server/internal/core/domain/weapons.go. Selection rides
// in button bits 5-6 (0 keeps the held weapon, w+1 selects weapon w).
export const WEAPONS = ["rifle", "scattergun", "lance"] as const;
export const BTN_WEAPON_MASK = 3 << 5;

export function btnSelect(weapon: number): number {
  return ((weapon + 1) << 5) & BTN_WEAPON_MASK;
}

export interface Vec {
  x: number;
  y: number;
}

export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface Arena {
  id: string;
  width: number;
  height: number;
  walls: Rect[];
}

function clamp(v: number, lo: number, hi: number): number {
  return v < lo ? lo : v > hi ? hi : v;
}

function circleHitsRect(cx: number, cy: number, r: Rect): boolean {
  const nx = clamp(cx, r.x, r.x + r.w);
  const ny = clamp(cy, r.y, r.y + r.h);
  const dx = cx - nx;
  const dy = cy - ny;
  // Values stay below 2^53, so double arithmetic is exact here.
  return dx * dx + dy * dy < PLAYER_RADIUS * PLAYER_RADIUS;
}

export function blocked(a: Arena, x: number, y: number): boolean {
  for (const w of a.walls) {
    if (circleHitsRect(x, y, w)) return true;
  }
  return false;
}

function moveAxis(a: Arena, p: Vec, delta: number, horizontal: boolean): Vec {
  let step = delta;
  while (step !== 0) {
    const n = { x: p.x, y: p.y };
    if (horizontal) n.x = clamp(p.x + step, PLAYER_RADIUS, a.width - PLAYER_RADIUS);
    else n.y = clamp(p.y + step, PLAYER_RADIUS, a.height - PLAYER_RADIUS);
    if (!blocked(a, n.x, n.y)) return n;
    step = Math.trunc(step / 2); // Go integer division truncates toward zero
  }
  return p;
}

export function move(a: Arena, p: Vec, buttons: number): Vec {
  let dx = 0;
  let dy = 0;
  if (buttons & BTN_LEFT) dx--;
  if (buttons & BTN_RIGHT) dx++;
  if (buttons & BTN_UP) dy--;
  if (buttons & BTN_DOWN) dy++;
  const speed = dx !== 0 && dy !== 0 ? DIAG_SPEED : MOVE_SPEED;
  if (dx !== 0) p = moveAxis(a, p, dx * speed, true);
  if (dy !== 0) p = moveAxis(a, p, dy * speed, false);
  return p;
}

/** Quantise an angle in radians to the 16-bit wire aim. */
export function aimFromAngle(rad: number): number {
  let turns = rad / (2 * Math.PI);
  turns -= Math.floor(turns);
  return Math.round(turns * 65536) & 0xffff;
}

export function angleFromAim(aim: number): number {
  return (aim * 2 * Math.PI) / 65536;
}
