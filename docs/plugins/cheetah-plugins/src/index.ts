import fs from 'fs';
import path from 'path';
import { LoadContext, Plugin, PluginContentLoadedActions } from '@docusaurus/types';
import axios, { AxiosError } from 'axios';
import slugify from 'slugify';

import { authHeaders } from './auth';
import * as markdown from './markdown';
import { getLatestRelease } from './release';
import { CheetahPlugin, CheetahPluginHeader, CheetahPluginIndexEntry, Content } from './types';

async function loadContent(): Promise<Content> {
  const file = path.join(__dirname, '..', 'plugins.json');

  const pluginsIndex = JSON.parse(fs.readFileSync(file).toString()) as { plugins: CheetahPluginIndexEntry[] };

  const plugins = (
    await Promise.all(
      pluginsIndex.plugins.map(async (i): Promise<CheetahPlugin | undefined> => {
        let docsContent: string;
        try {
          const response = await axios(i.docs, { headers: authHeaders(i.docs) });
          docsContent = response.data;
        } catch (e) {
          const axiosError = e as AxiosError;
          console.error(
            "Can't fetch docs file",
            i.docs,
            axiosError.message,
            axiosError.response?.status,
            axiosError.response?.statusText,
          );
          return undefined;
        }

        let docsHeader: CheetahPluginHeader;
        try {
          docsHeader = markdown.getHeader<CheetahPluginHeader>(docsContent);
        } catch (e) {
          console.error("Can't get header from docs file", i.docs, (e as Error).message);
          return undefined;
        }

        const docsBody = await markdown.getContent(docsContent);

        if (!docsHeader.name) {
          return undefined;
        }

        let pluginIconDataUrl: string | undefined;
        if (docsHeader.icon) {
          try {
            const response = await axios(docsHeader.icon, {
              responseType: 'arraybuffer',
            });

            const imgType = response.headers['content-type'];
            if (imgType) {
              pluginIconDataUrl = `data:${imgType.toString()};base64,${Buffer.from(response.data, 'binary').toString(
                'base64',
              )}`;
            }
          } catch (e) {
            console.error("Can't fetch plugin icon", docsHeader.icon, (e as AxiosError).message);
          }
        }

        const latestRelease = await getLatestRelease(i.docs);

        return {
          name: docsHeader.name,
          slug: slugify(docsHeader.name, { lower: true, strict: true }),
          url: docsHeader.url,
          icon: docsHeader.icon,
          description: docsHeader.description,
          docs: docsBody,
          tags: docsHeader.tags || [],
          author: docsHeader.author,
          containerImage: docsHeader.containerImage,
          containerImageUrl: docsHeader.containerImageUrl,
          verified: i.verified || false,
          iconDataUrl: pluginIconDataUrl,
          latestRelease,
        } satisfies CheetahPlugin;
      }),
    )
  ).filter<CheetahPlugin>((plugin): plugin is CheetahPlugin => plugin !== undefined);

  return {
    plugins,
  };
}

async function contentLoaded({
  content: { plugins },
  actions,
}: {
  content: Content;
  actions: PluginContentLoadedActions;
}): Promise<void> {
  const { createData, addRoute } = actions;

  const pluginsJsonPath = await createData('plugins.json', JSON.stringify(plugins));

  await Promise.all(
    plugins.map(async (plugin, i) => {
      const pluginJsonPath = await createData(`plugin-${i}.json`, JSON.stringify(plugin));

      addRoute({
        path: `/plugins/${plugin.slug}`,
        component: '@theme/CheetahPlugin',
        modules: {
          plugin: pluginJsonPath,
        },
        exact: true,
      });
    }),
  );

  addRoute({
    path: '/plugins',
    component: '@theme/CheetahPluginList',
    modules: {
      plugins: pluginsJsonPath,
    },
    exact: true,
  });
}

export default function pluginCheetahPluginsIndex(context: LoadContext, options: any): Plugin<Content> {
  return {
    name: 'cheetah-plugins',
    loadContent,
    contentLoaded,
    getThemePath() {
      return path.join(__dirname, '..', 'dist', 'theme');
    },
    getTypeScriptThemePath() {
      return path.join(__dirname, '..', 'src', 'theme');
    },
    getPathsToWatch() {
      return [path.join(__dirname, '..', 'dist', '**', '*.{js,jsx,css}')];
    },
  };
}

const getSwizzleComponentList = (): string[] => {
  return ['CheetahPluginList', 'CheetahPlugin'];
};

export { getSwizzleComponentList };
