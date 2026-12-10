<script lang="ts">
	import {
		Dialog,
		DialogContent,
		DialogDescription,
		DialogFooter,
		DialogHeader,
		DialogTitle
	} from '$lib/components/ui/dialog';
	import { Dialog as DialogPrimitive } from 'bits-ui';
	import { Button } from '$lib/components/ui/button';
	import { rpcClient } from '$lib/api/rpc-client';
	import { toast } from 'svelte-sonner';
	import { Loader2, Save, X, Maximize2, Minimize2 } from '@lucide/svelte';
	import type { FileInfo } from '$lib/proto/discopanel/v1/file_pb';
	import type * as Monaco from 'monaco-editor';
	import { loadMonaco } from '$lib/monaco/loader';

	interface Props {
		serverId: string;
		file: FileInfo | null;
		open: boolean;
		onClose: () => void;
		onSave?: () => void;
	}

	let { serverId, file, open = false, onClose, onSave }: Props = $props();

	let content = $state('');
	let originalContent = $state('');
	let loading = $state(false);
	let saving = $state(false);
	let isDirty = $derived(content !== originalContent);
	let isFullscreen = $state(false);
	let editorContainer = $state<HTMLDivElement>();
	let editor = $state.raw<Monaco.editor.IStandaloneCodeEditor | null>(null);
	// True while the Monaco chunk is being fetched for this dialog session
	let editorLoading = $state(false);
	let editorFailed = $state(false);
	let loadedFilePath = $state<string | null>(null);
	let resizeObserver = $state<ResizeObserver | null>(null);
	let contentLoaded = $state(false);

	// Load file content when dialog opens
	$effect(() => {
		if (open && file && !file.isDir && file.path !== loadedFilePath) {
			loadedFilePath = file.path;
			loadFileContent();
		}
	});

	// Reset state when dialog closes
	$effect(() => {
		if (!open) {
			content = '';
			originalContent = '';
			isFullscreen = false;
			loadedFilePath = null;
			contentLoaded = false;
			editorFailed = false;
			if (editor) {
				editor.dispose();
				editor = null;
			}
			if (resizeObserver) {
				resizeObserver.disconnect();
				resizeObserver = null;
			}
		}
	});

	// Create editor when content is loaded
	$effect(() => {
		if (
			open &&
			editorContainer &&
			contentLoaded &&
			!editor &&
			!loading &&
			!editorLoading &&
			!editorFailed
		) {
			createEditor();
		}
	});

	// Cleanup on unmount
	$effect(() => {
		return () => {
			if (editor) {
				editor.dispose();
			}
			if (resizeObserver) {
				resizeObserver.disconnect();
			}
		};
	});

	async function loadFileContent() {
		if (!file) return;

		loading = true;
		try {
			const response = await rpcClient.file.getFile({ serverId: serverId, path: file.path });
			const text = new TextDecoder().decode(response.content);
			content = text;
			originalContent = text;
			contentLoaded = true;
		} catch {
			toast.error('Failed to load file content');
			onClose();
		} finally {
			loading = false;
		}
	}

	async function handleSave() {
		if (!file || !isDirty) return;

		saving = true;
		try {
			await rpcClient.file.updateFile({
				serverId: serverId,
				path: file.path,
				content: new TextEncoder().encode(content)
			});
			toast.success('File saved successfully');
			originalContent = content;
			onSave?.();
		} catch {
			toast.error('Failed to save file');
		} finally {
			saving = false;
		}
	}

	function handleClose() {
		if (isDirty) {
			const confirmed = confirm('You have unsaved changes. Are you sure you want to close?');
			if (!confirmed) return;
		}
		onClose();
	}

	async function createEditor() {
		if (!editorContainer) return;
		const container = editorContainer;
		const path = loadedFilePath;

		editorLoading = true;
		let monaco: Awaited<ReturnType<typeof loadMonaco>>;
		try {
			monaco = await loadMonaco();
		} catch {
			editorFailed = true; // don't retry in a loop; reopening the dialog retries
			toast.error('Failed to load the code editor');
			return;
		} finally {
			editorLoading = false;
		}
		// The dialog may have closed or switched files while Monaco was loading
		if (!open || editor || path !== loadedFilePath || container !== editorContainer) return;

		// Determine if file is large (over 100KB)
		const isLargeFile = content.length > 100000;

		const instance = monaco.editor.create(container, {
			value: content,
			language: file ? getFileLanguage(file.name) : 'plaintext',
			theme: 'vs-dark',
			fontSize: 14,
			fontFamily: "'JetBrains Mono', 'Monaco', 'Consolas', 'Courier New', monospace",
			minimap: { enabled: !isFullscreen && !isLargeFile },
			scrollBeyondLastLine: false,
			wordWrap: isLargeFile ? 'off' : 'on',
			lineNumbers: 'on',
			renderWhitespace: 'selection',
			bracketPairColorization: { enabled: !isLargeFile },
			formatOnPaste: false, // Disable for performance
			formatOnType: false, // Disable for performance
			automaticLayout: false, // We'll handle resize manually
			fixedOverflowWidgets: true,
			suggest: {
				showWords: !isLargeFile,
				showSnippets: !isLargeFile
			},
			// Additional performance optimizations
			folding: !isLargeFile,
			renderLineHighlight: 'line',
			scrollbar: {
				useShadows: false // Improves scrolling performance
			},
			mouseWheelZoom: false,
			quickSuggestions: !isLargeFile
		});

		// Manual resize handling for better performance
		editor = instance;
		resizeObserver = new ResizeObserver(() => {
			instance.layout();
		});
		resizeObserver.observe(container);

		// Add save shortcut
		instance.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
			handleSave();
		});

		// Track content changes
		instance.onDidChangeModelContent(() => {
			content = instance.getValue();
		});

		// Focus editor
		instance.focus();
	}

	function getFileLanguage(fileName: string): string {
		const ext = fileName.toLowerCase().split('.').pop() || '';
		const languageMap: Record<string, string> = {
			js: 'javascript',
			ts: 'typescript',
			jsx: 'javascript',
			tsx: 'typescript',
			json: 'json',
			yml: 'yaml',
			yaml: 'yaml',
			toml: 'toml',
			properties: 'properties',
			conf: 'conf',
			cfg: 'ini',
			ini: 'ini',
			xml: 'xml',
			html: 'html',
			css: 'css',
			scss: 'scss',
			sass: 'sass',
			less: 'less',
			md: 'markdown',
			py: 'python',
			java: 'java',
			cpp: 'cpp',
			c: 'c',
			h: 'c',
			cs: 'csharp',
			go: 'go',
			rs: 'rust',
			php: 'php',
			rb: 'ruby',
			lua: 'lua',
			sh: 'bash',
			bash: 'bash',
			zsh: 'bash',
			fish: 'bash',
			ps1: 'powershell',
			bat: 'batch',
			cmd: 'batch',
			dockerfile: 'dockerfile',
			makefile: 'makefile',
			gradle: 'groovy',
			groovy: 'groovy',
			kt: 'kotlin',
			swift: 'swift',
			r: 'r',
			scala: 'scala',
			sql: 'sql',
			pl: 'perl',
			vim: 'vim'
		};
		return languageMap[ext] || 'plaintext';
	}

	function toggleFullscreen() {
		isFullscreen = !isFullscreen;
		if (editor) {
			editor.updateOptions({
				minimap: { enabled: !isFullscreen }
			});
		}
	}
</script>

<Dialog {open} onOpenChange={(isOpen) => !isOpen && handleClose()}>
	<DialogContent
		showCloseButton={false}
		class={isFullscreen
			? 'flex h-[95vh] w-[95vw]! max-w-[95vw]! flex-col sm:max-w-[95vw]!'
			: 'flex h-[85vh] w-[90vw]! max-w-[90vw]! flex-col sm:max-w-[90vw]!'}
	>
		<div class="absolute top-4 right-4 flex gap-1">
			<button
				onclick={toggleFullscreen}
				title={isFullscreen ? 'Exit fullscreen' : 'Enter fullscreen'}
				class="inline-flex h-9 w-9 items-center justify-center rounded-md text-sm font-medium ring-offset-background transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50"
			>
				{#if isFullscreen}
					<Minimize2 class="h-4 w-4" />
				{:else}
					<Maximize2 class="h-4 w-4" />
				{/if}
			</button>
			<DialogPrimitive.Close
				class="inline-flex h-9 w-9 items-center justify-center rounded-md text-sm font-medium ring-offset-background transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50"
			>
				<X class="h-4 w-4" />
				<span class="sr-only">Close</span>
			</DialogPrimitive.Close>
		</div>
		<DialogHeader class="shrink-0">
			<DialogTitle class="flex items-center gap-2">
				{#if file}
					{file.name}
					{#if isDirty}
						<span class="text-sm text-muted-foreground">●</span>
					{/if}
				{:else}
					File Editor
				{/if}
			</DialogTitle>
			<DialogDescription>
				{#if file}
					{file.path}
				{/if}
			</DialogDescription>
		</DialogHeader>

		<div class="relative min-h-0 flex-1 overflow-hidden rounded-md border bg-background">
			{#if loading || editorLoading}
				<div class="absolute inset-0 z-10 flex items-center justify-center bg-background/80">
					<Loader2 class="h-8 w-8 animate-spin" />
				</div>
			{/if}
			<div bind:this={editorContainer} class="h-full w-full"></div>
		</div>

		<DialogFooter class="shrink-0">
			<div class="flex w-full items-center justify-between">
				<div class="flex items-center gap-4 text-sm text-muted-foreground">
					<span>
						{#if file}
							{getFileLanguage(file.name).toUpperCase()}
						{:else}
							PLAIN TEXT
						{/if}
					</span>
					<span>
						{content.split('\n').length} lines, {content.length} characters
					</span>
					{#if isDirty}
						<span class="text-orange-500">● Modified</span>
					{:else}
						<span class="text-green-500">● Saved</span>
					{/if}
				</div>
				<div class="flex items-center gap-2">
					<span class="text-xs text-muted-foreground"> Ctrl+S to save </span>
					<Button variant="outline" onclick={handleClose}>
						<X class="mr-2 h-4 w-4" />
						Close
					</Button>
					<Button
						onclick={handleSave}
						disabled={!isDirty || saving || loading}
						variant={isDirty ? 'default' : 'secondary'}
					>
						{#if saving}
							<Loader2 class="mr-2 h-4 w-4 animate-spin" />
						{:else}
							<Save class="mr-2 h-4 w-4" />
						{/if}
						Save
					</Button>
				</div>
			</div>
		</DialogFooter>
	</DialogContent>
</Dialog>
