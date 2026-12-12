import type { User } from '~/lib/api/types';

declare global {
  interface Window {
    CHEETAH_USER: User | undefined;
    CHEETAH_VERSION: string | undefined;
    CHEETAH_SKIP_VERSION_CHECK: boolean | undefined;
    CHEETAH_CSRF: string | undefined;
    CHEETAH_ROOT_PATH: string | undefined;
    CHEETAH_ENABLE_SWAGGER: boolean | undefined;
    CHEETAH_USER_REGISTERED_AGENTS: boolean | undefined;
    CHEETAH_MAX_PIPELINE_LOG_LINE_COUNT: number | undefined;
    CHEETAH_DEFAULT_CONFIG_PATHS: string[] | undefined;
    CHEETAH_PERM_SYNC_INTERVAL: number | undefined;
  }
}

export default () => ({
  user: window.CHEETAH_USER ?? null,
  version: window.CHEETAH_VERSION,
  skipVersionCheck: window.CHEETAH_SKIP_VERSION_CHECK === true || false,
  csrf: window.CHEETAH_CSRF ?? null,
  rootPath: window.CHEETAH_ROOT_PATH ?? '',
  enableSwagger: window.CHEETAH_ENABLE_SWAGGER === true || false,
  userRegisteredAgents: window.CHEETAH_USER_REGISTERED_AGENTS || false,
  maxPipelineLogLineCount: window.CHEETAH_MAX_PIPELINE_LOG_LINE_COUNT ?? 5000,
  defaultConfigPaths: window.CHEETAH_DEFAULT_CONFIG_PATHS || [],
  permSyncInterval: window.CHEETAH_PERM_SYNC_INTERVAL ?? 3600,
});
