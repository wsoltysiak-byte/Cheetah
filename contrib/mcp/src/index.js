#!/usr/bin/env node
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

import { CheetahClient } from './client.js';
import { filterTools, loadConfig } from './config.js';
import { McpServer } from './server.js';
import { createTools } from './tools.js';

const log = (message) => process.stderr.write(`cheetah-mcp: ${message}\n`);

let config;
try {
  config = loadConfig(process.env);
} catch (err) {
  log(err.message);
  process.exit(1);
}

const { enabled, unmatched } = filterTools(createTools(new CheetahClient(config)), config);
for (const pattern of unmatched) log(`warning: tool pattern "${pattern}" matches no tool`);
if (enabled.length === 0) log('warning: no tools are enabled');

await new McpServer({ tools: enabled, input: process.stdin, output: process.stdout, log }).serve();
