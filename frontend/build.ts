import { build } from 'vite';
import { viteSingleFile } from 'vite-plugin-singlefile';
import config from './vite.config';

// The deployed Go server exposes three HTML routes without an assets directory.
for (const [name, input] of Object.entries(config.build!.rollupOptions!.input!)) {
  await build({
    configFile: false,
    resolve: config.resolve,
    plugins: [...config.plugins!, viteSingleFile()],
    build: {
      emptyOutDir: name === 'admin',
      rollupOptions: { input },
    },
  });
}
