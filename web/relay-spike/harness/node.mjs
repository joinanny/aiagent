// Node only: read internal/relaycrypto/testdata/vectors.json (the file Go generates; never copied here).
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

export const VECTORS_PATH = fileURLToPath(new URL('../../../internal/relaycrypto/testdata/vectors.json', import.meta.url));
export const loadVectors = (path = VECTORS_PATH) => JSON.parse(readFileSync(path, 'utf8'));
