<script lang="ts">
	import { untrack } from 'svelte';
	import type * as Monaco from 'monaco-editor';
	import { loadMonaco, type MonacoApi } from '$lib/monaco/loader';

	interface Props {
		value?: string;
		language?: string;
		readOnly?: boolean;
		height?: string;
		onChange?: (value: string) => void;
	}

	let {
		value = '',
		language = 'json',
		readOnly = false,
		height = '300px',
		onChange
	}: Props = $props();

	let container = $state<HTMLDivElement>();
	let monaco: MonacoApi | null = null;
	// $state so the value/option effects re-run once the editor finishes loading
	let editor = $state.raw<Monaco.editor.IStandaloneCodeEditor | null>(null);
	let loadError = $state<string | null>(null);
	let resizeObserver: ResizeObserver | null = null;

	// Guards onChange from firing while we push an external value into the editor
	let applyingExternal = false;

	// Create the editor when the container mounts. Monaco is loaded lazily so
	// pages that never show an editor don't download it.
	$effect(() => {
		const el = container;
		if (!el) return;

		let disposed = false;
		loadMonaco()
			.then((m) => {
				if (disposed) return;
				monaco = m;
				const instance = m.editor.create(el, {
					value: untrack(() => value),
					language: untrack(() => language),
					readOnly: untrack(() => readOnly),
					theme: 'vs-dark',
					fontSize: 12,
					fontFamily: "'JetBrains Mono', 'Fira Code', 'Monaco', 'Consolas', monospace",
					minimap: { enabled: false },
					scrollBeyondLastLine: false,
					wordWrap: 'on',
					lineNumbers: 'on',
					automaticLayout: false,
					fixedOverflowWidgets: true,
					scrollbar: { useShadows: false }
				});

				instance.onDidChangeModelContent(() => {
					if (applyingExternal) return;
					onChange?.(instance.getValue());
				});

				resizeObserver = new ResizeObserver(() => instance.layout());
				resizeObserver.observe(el);
				editor = instance;
			})
			.catch((err) => {
				if (!disposed) loadError = err instanceof Error ? err.message : String(err);
			});

		return () => {
			disposed = true;
			resizeObserver?.disconnect();
			resizeObserver = null;
			editor?.dispose();
			editor = null;
		};
	});

	// Push external value changes into the editor
	$effect(() => {
		const next = value;
		if (editor && editor.getValue() !== next) {
			applyingExternal = true;
			editor.setValue(next);
			applyingExternal = false;
		}
	});

	// Reflect read-only and language changes without recreating
	$effect(() => {
		editor?.updateOptions({ readOnly });
	});

	$effect(() => {
		const model = editor?.getModel();
		if (model && monaco) monaco.editor.setModelLanguage(model, language);
	});
</script>

<div
	bind:this={container}
	style="height: {height}; width: 100%;"
	class="relative overflow-hidden rounded-md border border-border/50"
>
	{#if loadError}
		<div class="absolute inset-0 p-3 text-sm text-destructive">
			Failed to load the editor: {loadError}
		</div>
	{:else if !editor}
		<div class="absolute inset-0 p-3 text-sm text-muted-foreground">Loading editor…</div>
	{/if}
</div>
