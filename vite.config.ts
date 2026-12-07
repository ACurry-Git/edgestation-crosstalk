import { widget } from '@edgestation/sdk/vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vite';

/**
 * `src/main.ts` becomes one `dist/main.js` file that contains the Svelte runtime. Components add
 * their styles to the shadow root of the widget when they mount (`emitCss: false`).
 */
export default defineConfig({
	plugins: [
		svelte({ configFile: false, emitCss: false, compilerOptions: { runes: true } }),
		widget()
	]
});
