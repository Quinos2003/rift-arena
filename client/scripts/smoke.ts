import { decodeWelcome, decodeMatchEnd, encodeHello, encodeSpectate, msgType, MSG_WELCOME, MSG_SNAPSHOT, MSG_MATCH_END, MSG_QUEUE } from "../src/protocol";
import { Predictor } from "../src/predict";
import { BTN_FIRE, BTN_DOWN, BTN_UP, aimFromAngle } from "../src/sim";

// Headless smoke test: two bots join through matchmaking and play for a few
// seconds over a real WebSocket. Usage: RIFT_URL=ws://localhost:8080/ws npm run smoke
const URL = process.env.RIFT_URL ?? "ws://localhost:8080/ws";
const SECONDS = Number(process.env.RIFT_SECONDS ?? 8);

function bot(name: string, shoot: boolean): Promise<string> {
  return new Promise((resolve) => {
    const ws = new WebSocket(URL);
    ws.binaryType = "arraybuffer";
    let p: Predictor | undefined;
    let snaps = 0, queue = 0;
    let t = 0;
    ws.onopen = () => ws.send(encodeHello(name, "", ""));
    ws.onmessage = (ev) => {
      const b = new Uint8Array(ev.data as ArrayBuffer);
      const ty = msgType(b);
      if (ty === MSG_QUEUE) queue++;
      if (ty === MSG_WELCOME) { p = new Predictor(decodeWelcome(b)); }
      if (ty === MSG_SNAPSHOT && p) { p.handleSnapshot(b, performance.now()); snaps++; }
      if (ty === MSG_MATCH_END) resolve(`${name}: match end ${JSON.stringify(decodeMatchEnd(b))}`);
    };
    const iv = setInterval(() => {
      if (!p || !p.latest) return;
      p.advance(1 / 60);
      t++;
      let btn = (t >> 5) & 1 ? BTN_UP : BTN_DOWN;
      let aim = 0;
      if (shoot) {
        const other = p.latest.entities.find((e) => e.id !== p!.self);
        if (other) {
          const ip = p.interpolated(other.id, p.renderTime());
          if (ip && ip.alive) { aim = aimFromAngle(Math.atan2(ip.pos.y - p.pos.y, ip.pos.x - p.pos.x)); btn |= BTN_FIRE; }
        }
      }
      p.step(btn, aim);
      ws.send(p.inputPacket());
    }, 1000 / 60);
    setTimeout(() => {
      clearInterval(iv);
      const me = p?.latest?.entities.find((e) => e.id === p!.self);
      resolve(`${name}: queueMsgs=${queue} snaps=${snaps} pending=${p?.pendingCount} mispredict=${p?.mispredictions} missingBase=${p?.missingBase} interp=${p?.interpDelay.toFixed(1)} lastSnapB=${p?.lastSnapshotBytes} score=${JSON.stringify(p?.latest?.score)} kills=${me?.kills} deaths=${me?.deaths} predicted=${JSON.stringify(p?.pos)} server=${JSON.stringify(me && {x: me.x, y: me.y})}`);
      ws.close();
    }, SECONDS * 1000);
  });
}
// A spectator joins once the match is running and acks what it sees.
function watcher(): Promise<string> {
  return new Promise((resolve) => {
    setTimeout(() => {
      const ws = new WebSocket(URL);
      ws.binaryType = "arraybuffer";
      let p: Predictor | undefined;
      let frames = 0;
      ws.onopen = () => ws.send(encodeSpectate(""));
      ws.onmessage = (ev) => {
        const b = new Uint8Array(ev.data as ArrayBuffer);
        const ty = msgType(b);
        if (ty === MSG_WELCOME) p = new Predictor(decodeWelcome(b));
        if (ty === MSG_SNAPSHOT && p?.handleSnapshot(b, performance.now())) {
          frames++;
          ws.send(p.inputPacket());
        }
      };
      setTimeout(() => {
        resolve(`watcher: self=${p?.self} frames=${frames} lastSnapB=${p?.lastSnapshotBytes} tick=${p?.latest?.tick}`);
        ws.close();
      }, (SECONDS - 3) * 1000);
    }, 2000);
  });
}
const out = await Promise.all([bot("alpha", true), bot("bravo", false), watcher()]);
console.log(out.join("\n"));
process.exit(0);
