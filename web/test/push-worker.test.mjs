import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

const events = new Map();
const shown = [];
const destinations = [];
let windows = [];
const origin = 'https://agentgate.example.test';
const self = {
  location: { origin },
  addEventListener(name, fn) { events.set(name, fn); },
  registration: { showNotification: async (title, options) => shown.push({title, options}) },
  clients: { matchAll: async () => windows, openWindow: async (url) => destinations.push(url) },
};
vm.runInNewContext(await readFile(new URL('../public/sw.js', import.meta.url), 'utf8'), {self, URL});

async function fire(name, data) {
  let task;
  events.get(name)({ ...data, waitUntil(promise) { task = promise; } });
  assert.ok(task);
  await task;
}

const target = '/#/term/3/codex-phone?from=attention';
await fire('push', {data:{json: () => ({target, tag:'0123456789abcdef01234567', question:'private test content'})}});
assert.equal(shown[0].title, 'AgentGate');
assert.equal(shown[0].options.data.target, target);
assert.equal(shown[0].options.body.includes('private'), false);
await fire('notificationclick', {notification:{close(){}, data:shown[0].options.data}});
assert.deepEqual(destinations, [origin + target]);

let focus = 0;
windows = [{url:origin + '/#/hosts', async navigate(url) { destinations.push(url); return this; }, async focus() { focus++; }}];
await fire('notificationclick', {notification:{close(){}, data:shown[0].options.data}});
assert.equal(focus, 1);
assert.equal(destinations[1], origin + target);
const messages = [];
windows.push({url:origin + target, postMessage(message) { messages.push(message); }, async focus() { focus++; }});
await fire('notificationclick', {notification:{close(){}, data:shown[0].options.data}});
assert.equal(focus, 2);
assert.equal(destinations.length, 2);
assert.equal(messages[0].type, 'agentgate:notification-open');
assert.equal(messages[0].hash, target.slice(1));
await fire('push', {data:{json: () => ({target:'https://other.example/path', tag:'invalid'})}});
assert.equal(shown[1].options.data.target, '/#/hosts');
await fire('push', {data:{json(){ throw new Error('malformed'); }}});
assert.equal(shown[2].options.data.target, '/#/hosts');
const taskTarget = `${target}&task=42&role=reviewer`;
await fire('push', {data:{json: () => ({target: taskTarget})}});
assert.equal(shown[3].options.data.target, taskTarget);
assert.equal(events.has('fetch'), false);
console.log('Worker shows generic alerts, opens or focuses the correct terminal, and keeps fallback navigation on its own origin.');
