import CheetahClient from '~/lib/api';

import useConfig from './useConfig';

let apiClient: CheetahClient | undefined;

export default (): CheetahClient => {
  if (!apiClient) {
    const config = useConfig();
    const server = config.rootPath;
    const token = null;
    const csrf = config.csrf ?? null;

    apiClient = new CheetahClient(server, token, csrf);
  }

  return apiClient;
};
