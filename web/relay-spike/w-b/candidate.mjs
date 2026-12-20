// The V2 harness adapter for candidate W-B (device from relay.mjs, test server from testserver.mjs).
import { x25519 } from '@noble/curves/ed25519.js';
import * as relay from './relay.mjs';
import { createTestServer } from './testserver.mjs';

export async function load() {
  return {
    name: 'W-B (noble + JS Noise)',
    constants: relay.constants,
    publicKey: (priv) => x25519.getPublicKey(priv),
    serverId: relay.serverId,
    deviceHash: relay.deviceHash,
    prologue: relay.prologue,
    device: (o) => relay.createDevice(o),
    server: (o) => createTestServer(o),
    mux: relay.mux,
  };
}
