import tailwindcss from '@tailwindcss/vite';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig, type Plugin } from 'vite';
import { execSync } from 'child_process';
import { readFileSync, existsSync } from 'fs';
import { join } from 'path';
import { homedir } from 'os';

// Get version from env for CI builds || version file || git tag for local
function getVersion() {
	if (process.env.APP_VERSION) {
		return process.env.APP_VERSION;
	}

	// Check version file stored in home
	try {
		const versionFile = join(homedir(), '.discopanel');
		if (existsSync(versionFile)) {
			const version = readFileSync(versionFile, 'utf8').trim();
			if (version) return version;
		}
	} catch {
		/* ignore */
	}

	// Derive version from git tags
	try {
		const version = execSync('git describe --tags --always').toString().trim();
		if (version) return version;
	} catch {
		/* ignore */
	}

	return 'dev'; // default
}

// Monaco and its web workers are browser-only and are loaded lazily through
// src/lib/monaco/loader.ts. Without this stub the SSR build (which SvelteKit
// always runs, even with `ssr = false`) bundles all Monaco workers a second
// time, which roughly doubles build time and memory for no benefit.
function monacoSsrStub(): Plugin {
	const STUB_ID = '\0monaco-ssr-stub';
	return {
		name: 'discopanel:monaco-ssr-stub',
		enforce: 'pre',
		resolveId(id, importer, options) {
			if (
				options?.ssr &&
				id === './setup' &&
				importer?.replace(/\\/g, '/').endsWith('/lib/monaco/loader.ts')
			) {
				return STUB_ID;
			}
			return null;
		},
		load(id) {
			if (id === STUB_ID) return 'export const monaco = undefined;';
			return null;
		}
	};
}

export default defineConfig({
	plugins: [monacoSsrStub(), tailwindcss(), sveltekit()],
	define: {
		__APP_VERSION__: JSON.stringify(getVersion())
	},
	server: {
		proxy: {
			'/api': {
				target: 'http://localhost:8080',
				changeOrigin: true
			},
			// Proxy Connect RPC service paths
			'/discopanel.v1': {
				target: 'http://localhost:8080',
				changeOrigin: true
			},
			// Proxy gRPC reflection service
			'/grpc.reflection': {
				target: 'http://localhost:8080',
				changeOrigin: true
			},
			// Proxy Connect service paths
			'/connect': {
				target: 'http://localhost:8080',
				changeOrigin: true
			},
			// Proxy WebSocket connections
			'/ws': {
				target: 'ws://localhost:8080',
				ws: true,
				changeOrigin: true
			}
		}
	},
	optimizeDeps: {
		include: ['monaco-editor']
	}
});
