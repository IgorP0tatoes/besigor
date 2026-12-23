import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { FastifyBaseLogger } from 'fastify';
import type { AgentHub } from './agents.js';
import { AlertEngine, setAlert, setMute, type Category } from './alerts.js';
import { openDb } from './db.js';
import { bus } from './live.js';
import type { Sample } from './types.js';

const log = { error() {}, warn() {}, info() {} } as unknown as FastifyBaseLogger;

function sample(ts: number, cpu: number, disk = 50): Sample {
  return {
    ts, cpu, cpuUser: cpu, cpuSys: 0, cpuIowait: 0, cpuSteal: 0, load: [0, 0, 0],
    memUsed: 1, memTotal: 10, memBuffCache: 0, swapUsed: 0, swapTotal: 0,
    disks: [{ mount: '/', dev: 'vda', fs: 'ext4', total: 100, used: disk }],
    diskRead: 0, diskWrite: 0, net: [], rx: 0, tx: 0, uptime: 1,
  };
}

function setup() {
  const db = openDb(':memory:');
  db.prepare("INSERT INTO servers (id, name, token_hash, created_at, host_info, last_seen) VALUES ('s1', 'nl-1', 'h', 0, '{\"cores\":2}', 0)").run();
  const sent: { cat: Category; text: string }[] = [];
  let online = true;
  const agents = { isOnline: () => online } as unknown as AgentHub;
  const engine = new AlertEngine(db, agents, { notify: (cat, text) => sent.push({ cat, text }) }, log);
  engine.start();
  return { db, sent, engine, setOnline: (v: boolean) => (online = v) };
}

test('metric alert fires after the window is covered and resolves', () => {
  const { db, sent, engine } = setup();
  setAlert(db, 's1', { type: 'cpu', enabled: true, value: 80, minutes: 2 });
  const t0 = 1_700_000_000;
  for (let t = t0; t <= t0 + 60; t += 10) bus.publish({ type: 'live', serverId: 's1', sample: sample(t, 95) });
  engine.tick(t0 + 60);
  assert.equal(sent.length, 0, 'window of 2 min not covered yet');
  for (let t = t0 + 70; t <= t0 + 130; t += 10) bus.publish({ type: 'live', serverId: 's1', sample: sample(t, 95) });
  engine.tick(t0 + 120);
  assert.equal(sent.length, 1);
  assert.match(sent[0]!.text, /процессор/);
  engine.tick(t0 + 125);
  assert.equal(sent.length, 1, 'no repeats while firing');
  for (let t = t0 + 140; t <= t0 + 260; t += 10) bus.publish({ type: 'live', serverId: 's1', sample: sample(t, 5) });
  engine.tick(t0 + 260);
  assert.equal(sent.length, 2);
  assert.match(sent[1]!.text, /в норме/);
  engine.stop();
});

test('offline alert and recovery; mute suppresses messages', () => {
  const { db, sent, engine, setOnline } = setup();
  const now = 1_700_000_000;
  db.prepare('UPDATE servers SET last_seen = ?').run(now - 30);
  setOnline(false);
  engine.tick(now);
  assert.equal(sent.length, 0, 'down for 30s < 2 min');
  engine.tick(now + 120);
  assert.equal(sent.length, 1);
  assert.equal(sent[0]!.cat, 'offline');
  setOnline(true);
  engine.tick(now + 300);
  assert.match(sent[1]!.text, /снова в сети/);

  setMute(db, 's1', 4);
  setOnline(false);
  db.prepare('UPDATE servers SET last_seen = ?').run(now);
  engine.tick(now + 1000);
  assert.equal(sent.length, 2, 'muted server stays quiet');
  assert.equal(engine.active().length, 1, 'but the state is still tracked');
  engine.stop();
});

test('container stop and restart loop alerts', () => {
  const { sent, engine } = setup();
  const t0 = 1_700_000_000;
  const ct = (state: string, restarts = 0, id = 'abc') => ({
    id, name: 'remnawave', image: 'x', state, health: '', cpu: 1, mem: 1, memLimit: 0, rx: 0, tx: 0, restarts, started: 0, exitCode: state === 'exited' ? 137 : 0,
  });
  const push = (t: number, c: ReturnType<typeof ct>) => bus.publish({ type: 'live', serverId: 's1', sample: { ...sample(t, 1), containers: [c] } });

  push(t0, ct('running'));
  push(t0 + 10, ct('exited'));
  engine.tick(t0 + 30);
  assert.equal(sent.length, 0, 'grace period of 1 min');
  push(t0 + 70, ct('exited'));
  engine.tick(t0 + 75);
  assert.equal(sent.length, 1);
  assert.match(sent[0]!.text, /remnawave.*остановился.*137/);
  push(t0 + 80, ct('running'));
  engine.tick(t0 + 85);
  assert.match(sent[1]!.text, /снова работает/);

  for (let i = 1; i <= 3; i++) push(t0 + 90 + i * 30, ct('running', i));
  engine.tick(t0 + 200);
  assert.match(sent[2]!.text, /по кругу · 3 раз/);
  engine.stop();
});

test('cpu_temp and gpu_temp alerts fire, resolve and stay silent without sensors', () => {
  const { db, sent, engine } = setup();
  setAlert(db, 's1', { type: 'cpu_temp', enabled: true, value: 80, minutes: 1 });
  setAlert(db, 's1', { type: 'gpu_temp', enabled: true, value: 75, minutes: 1 });
  const t0 = 1_700_000_000;

  // Samples without sensors must not trigger anything
  for (let t = t0; t <= t0 + 70; t += 10) bus.publish({ type: 'live', serverId: 's1', sample: sample(t, 10) });
  engine.tick(t0 + 70);
  assert.equal(sent.length, 0);

  // Hot CPU + GPU for >1 min -> both fire
  for (let t = t0 + 80; t <= t0 + 160; t += 10) {
    bus.publish({
      type: 'live',
      serverId: 's1',
      sample: { ...sample(t, 50), cpuTemp: 88, gpus: [{ index: 0, name: 'GPU0', temp: 82 }] },
    });
  }
  engine.tick(t0 + 160);
  assert.equal(sent.length, 2);
  assert.ok(sent.some((m) => /температура cpu.*88.*°C/i.test(m.text)));
  assert.ok(sent.some((m) => /температура gpu.*82.*°C/i.test(m.text)));

  // Cool down -> both resolve
  for (let t = t0 + 170; t <= t0 + 250; t += 10) {
    bus.publish({
      type: 'live',
      serverId: 's1',
      sample: { ...sample(t, 10), cpuTemp: 55, gpus: [{ index: 0, name: 'GPU0', temp: 45 }] },
    });
  }
  engine.tick(t0 + 250);
  assert.equal(sent.length, 4);
  assert.match(sent[2]!.text, /в норме/);
  assert.match(sent[3]!.text, /в норме/);
  engine.stop();
});
