// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

const PREFIX = 'CHEETAH_';
const LEGACY_PREFIX = 'WOODPECKER_';

/**
 * Looks up a CHEETAH_* variable and falls back to the matching WOODPECKER_*
 * one only when the CHEETAH_* variable is unset (set-but-empty wins), the same
 * rule as shared/envx in the Go code base.
 */
export function lookup(env, key) {
  if (Object.hasOwn(env, key)) return env[key];
  if (key.startsWith(PREFIX)) {
    const legacy = LEGACY_PREFIX + key.slice(PREFIX.length);
    if (Object.hasOwn(env, legacy)) return env[legacy];
  }
  return undefined;
}

function parseBool(value, name) {
  if (value === undefined || value.trim() === '') return false;
  switch (value.trim().toLowerCase()) {
    case '1':
    case 'true':
    case 'yes':
    case 'on':
      return true;
    case '0':
    case 'false':
    case 'no':
    case 'off':
      return false;
    default:
      throw new Error(`${name} must be true or false, got "${value}"`);
  }
}

function parseList(value) {
  if (!value) return [];
  return value
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

/** Compiles a tool name pattern; `*` matches any run of characters. */
function patternToRegExp(pattern) {
  const source = pattern
    .split('*')
    .map((part) => part.replace(/[.+?^${}()|[\]\\]/g, '\\$&'))
    .join('.*');
  return new RegExp(`^${source}$`);
}

export function loadConfig(env = process.env) {
  const rawUrl = (lookup(env, 'CHEETAH_URL') ?? '').trim();
  const token = (lookup(env, 'CHEETAH_TOKEN') ?? '').trim();
  if (!rawUrl) throw new Error('CHEETAH_URL (or WOODPECKER_URL) is required');
  if (!token) throw new Error('CHEETAH_TOKEN (or WOODPECKER_TOKEN) is required');

  let url;
  try {
    url = new URL(rawUrl);
  } catch {
    throw new Error(`CHEETAH_URL is not a valid URL: ${rawUrl}`);
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw new Error('CHEETAH_URL must use http or https');
  }
  // The server root, not the API root. Keep any sub-path of a reverse proxy.
  const baseUrl = `${url.origin}${url.pathname.replace(/\/+$/, '')}`;

  return {
    baseUrl,
    token,
    readOnly: parseBool(lookup(env, 'CHEETAH_MCP_READ_ONLY'), 'CHEETAH_MCP_READ_ONLY'),
    allow: parseList(lookup(env, 'CHEETAH_MCP_ALLOW_TOOLS')),
    deny: parseList(lookup(env, 'CHEETAH_MCP_DENY_TOOLS')),
  };
}

/**
 * Applies read-only mode and the allow/deny lists. An empty allow list allows
 * every tool; deny always wins. Returns the enabled tools plus the patterns
 * that matched nothing, so typos are reported instead of silently ignored.
 */
export function filterTools(tools, { readOnly, allow, deny }) {
  const allowRes = allow.map((p) => [p, patternToRegExp(p)]);
  const denyRes = deny.map((p) => [p, patternToRegExp(p)]);
  const unmatched = [...allow, ...deny].filter((p) => !tools.some((t) => patternToRegExp(p).test(t.name)));

  const enabled = tools.filter((tool) => {
    if (readOnly && !tool.annotations.readOnlyHint) return false;
    if (allow.length > 0 && !allowRes.some(([, re]) => re.test(tool.name))) return false;
    return !denyRes.some(([, re]) => re.test(tool.name));
  });
  return { enabled, unmatched };
}
