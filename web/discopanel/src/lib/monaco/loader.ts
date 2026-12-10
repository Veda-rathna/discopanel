import type * as Monaco from 'monaco-editor';

export type MonacoApi = typeof Monaco;

let pending: Promise<MonacoApi> | null = null;

/**
 * Lazily load and configure Monaco. The first call downloads the editor chunk;
 * later calls reuse the same promise. Monaco is browser-only, so the SSR build
 * never includes it (the guard below lets the bundler drop the import there).
 */
export function loadMonaco(): Promise<MonacoApi> {
	if (import.meta.env.SSR) {
		return Promise.reject(new Error('Monaco is only available in the browser'));
	}
	if (!pending) {
		pending = import('./setup')
			.then((m) => m.monaco)
			.catch((err) => {
				pending = null; // allow a retry after a failed chunk load
				throw err;
			});
	}
	return pending;
}
