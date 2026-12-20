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

const ERROR_BODY_LIMIT = 500;

export class HttpError extends Error {
  constructor(status, method, path, body) {
    super(`${method} ${path} failed with HTTP ${status}${body ? `: ${body}` : ''}`);
    this.name = 'HttpError';
    this.status = status;
  }
}

/** Minimal Cheetah REST client. The token is only ever sent as a Bearer header. */
export class CheetahClient {
  constructor({ baseUrl, token }) {
    this.baseUrl = baseUrl;
    this.token = token;
  }

  /** Returns the raw Response after checking for success. */
  async request(method, path, { query, headers, body, signal, timeoutMs = 30_000 } = {}) {
    const url = new URL(`${this.baseUrl}/api${path}`);
    for (const [key, value] of Object.entries(query ?? {})) url.searchParams.append(key, String(value));

    const signals = [AbortSignal.timeout(timeoutMs)];
    if (signal) signals.push(signal);

    const res = await fetch(url, {
      method,
      redirect: 'error', // never replay the bearer token against another location
      signal: AbortSignal.any(signals),
      headers: {
        Authorization: `Bearer ${this.token}`,
        Accept: 'application/json, text/plain',
        ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
        ...headers,
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!res.ok) {
      const text = (await res.text().catch(() => '')).trim().slice(0, ERROR_BODY_LIMIT);
      throw new HttpError(res.status, method, path, text);
    }
    return res;
  }

  async json(method, path, options) {
    const res = await this.request(method, path, options);
    const text = await res.text();
    return text === '' ? null : JSON.parse(text);
  }
}

/**
 * Reads a response body and keeps only its last maxBytes bytes, without
 * buffering the whole body. Returns the tail and the total byte count.
 */
export async function readTail(res, maxBytes) {
  let tail = Buffer.alloc(0);
  let total = 0;
  if (!res.body) return { tail, total };
  for await (const chunk of res.body) {
    total += chunk.length;
    tail = Buffer.concat([tail, chunk]);
    if (tail.length > maxBytes * 2) tail = tail.subarray(tail.length - maxBytes);
  }
  if (tail.length > maxBytes) tail = tail.subarray(tail.length - maxBytes);
  return { tail, total };
}
