<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Label } from '$lib/components/ui/label';
	import { Select, SelectContent, SelectItem, SelectTrigger } from '$lib/components/ui/select';
	import { Switch } from '$lib/components/ui/switch';
	import { Badge } from '$lib/components/ui/badge';
	import { Alert, AlertDescription } from '$lib/components/ui/alert';
	import { rpcClient } from '$lib/api/rpc-client';
	import { create } from '@bufbuild/protobuf';
	import { toast } from 'svelte-sonner';
	import { Loader2, Package, Save, AlertTriangle } from '@lucide/svelte';
	import { ServerStatus, type Server } from '$lib/proto/discopanel/v1/common_pb';
	import { UpdateServerRequestSchema } from '$lib/proto/discopanel/v1/server_pb';
	import type { IndexedModpack, Version } from '$lib/proto/discopanel/v1/modpack_pb';

	interface Props {
		server: Server;
		onUpdate?: () => void;
	}

	let { server, onUpdate }: Props = $props();

	let modpack = $state<IndexedModpack | null>(null);
	let versions = $state<Version[]>([]);
	let loading = $state(true);
	let saving = $state(false);
	let loadError = $state('');

	// Form state
	let autoUpdate = $state(true);
	// '' = keep the version that is installed now
	let selectedVersion = $state('');

	let loadedFor = '';
	$effect(() => {
		const key = `${server.id}:${server.modpackId}:${server.modpackVersionId}:${server.modpackAutoUpdate}`;
		if (key !== loadedFor) {
			loadedFor = key;
			autoUpdate = server.modpackAutoUpdate;
			selectedVersion = matchVersionId(server.modpackVersionId);
			load();
		}
	});

	// The stored version may be a version number (older Modrinth servers); map it to an ID
	function matchVersionId(stored: string): string {
		if (!stored) return '';
		const found = versions.find((v) => v.id === stored || v.versionNumber === stored);
		return found ? found.id : stored;
	}

	async function load() {
		if (!server.modpackId) return;
		loading = true;
		loadError = '';
		try {
			const res = await rpcClient.modpack.getModpack({ id: server.modpackId });
			modpack = res.modpack ?? null;
			if (modpack && modpack.indexer !== 'manual') {
				const v = await rpcClient.modpack.getModpackVersions({
					id: server.modpackId,
					gameVersion: '',
					modLoader: ''
				});
				versions = v.versions || [];
				selectedVersion = matchVersionId(server.modpackVersionId);
			}
		} catch (e) {
			loadError = e instanceof Error ? e.message : 'Failed to load modpack versions';
		} finally {
			loading = false;
		}
	}

	let currentVersionId = $derived(matchVersionId(server.modpackVersionId));
	let isManual = $derived(modpack?.indexer === 'manual');
	let isStopped = $derived(server.status === ServerStatus.STOPPED);

	let isDirty = $derived(
		autoUpdate !== server.modpackAutoUpdate ||
			(!autoUpdate && selectedVersion !== '' && selectedVersion !== currentVersionId)
	);

	function versionLabel(id: string): string {
		const v = versions.find((x) => x.id === id || x.versionNumber === id);
		return v ? v.displayName || v.versionNumber || v.id : id;
	}

	let downgradeWarning = $derived.by(() => {
		if (autoUpdate || !selectedVersion || !currentVersionId) return false;
		const target = versions.find((v) => v.id === selectedVersion);
		const current = versions.find((v) => v.id === currentVersionId);
		if (!target || !current) return false;
		// Lower sort index = newer
		return target.sortIndex > current.sortIndex;
	});

	async function handleSave() {
		if (!isDirty) return;
		saving = true;
		try {
			const pinChoice = !autoUpdate && selectedVersion !== '';
			const request = create(UpdateServerRequestSchema, {
				id: server.id,
				modpackAutoUpdate: autoUpdate,
				// Only send the modpack when the version changes; turning auto-update off alone keeps the installed version
				modpackId: autoUpdate || pinChoice ? server.modpackId : '',
				modpackVersionId: pinChoice ? selectedVersion : ''
			});
			await rpcClient.server.updateServer(request);
			toast.success(
				autoUpdate
					? 'Modpack will update to the newest version when the server starts.'
					: 'Modpack version saved. Start the server to apply it.'
			);
			onUpdate?.();
		} catch (e) {
			toast.error(e instanceof Error ? e.message : 'Failed to update modpack settings');
		} finally {
			saving = false;
		}
	}
</script>

{#if server.modpackId}
	<div class="space-y-4 rounded-lg border p-4">
		<div class="flex items-center gap-3">
			{#if modpack?.logoUrl}
				<img src={modpack.logoUrl} alt="" class="h-10 w-10 rounded object-cover" />
			{:else}
				<Package class="h-10 w-10 text-muted-foreground" />
			{/if}
			<div class="min-w-0 flex-1">
				<h4 class="text-sm font-semibold">Modpack</h4>
				<p class="truncate text-xs text-muted-foreground">
					{modpack?.name || server.modpackId}
					{#if !loading && !isManual}
						· {server.modpackVersionId
							? `pinned to ${versionLabel(server.modpackVersionId)}`
							: 'following the newest version'}
					{/if}
				</p>
			</div>
		</div>

		{#if loading}
			<div class="text-xs text-muted-foreground">
				<Loader2 class="mr-1 inline h-3 w-3 animate-spin" /> Loading modpack versions...
			</div>
		{:else if isManual}
			<p class="text-xs text-muted-foreground">
				This modpack was uploaded manually, so it has a single version and never updates on its own.
			</p>
		{:else}
			{#if loadError}
				<Alert class="border-destructive/50">
					<AlertTriangle class="h-4 w-4" />
					<AlertDescription class="text-xs">{loadError}</AlertDescription>
				</Alert>
			{/if}

			<div class="flex items-center justify-between gap-4 rounded-lg bg-muted/50 p-4">
				<div class="space-y-0.5">
					<Label for="modpack_auto_update" class="cursor-pointer text-sm font-medium"
						>Auto-update modpack</Label
					>
					<p class="text-xs text-muted-foreground">
						When on, the server upgrades to the newest modpack version every time it starts. Turn it
						off to keep the current version.
					</p>
				</div>
				<Switch
					id="modpack_auto_update"
					checked={autoUpdate}
					disabled={saving}
					onCheckedChange={(checked) => {
						autoUpdate = checked;
						if (checked) selectedVersion = '';
						else selectedVersion = currentVersionId;
					}}
				/>
			</div>

			<div class="space-y-2">
				<Label for="modpack_version" class="text-sm font-medium">Modpack Version</Label>
				<Select
					type="single"
					value={autoUpdate ? '' : selectedVersion}
					onValueChange={(v) => (selectedVersion = v || '')}
					disabled={autoUpdate || saving || versions.length === 0}
				>
					<SelectTrigger id="modpack_version" class="h-10">
						<span>
							{#if autoUpdate}
								Newest version (auto-update)
							{:else if selectedVersion}
								{versionLabel(selectedVersion)}{selectedVersion === currentVersionId
									? ' (current)'
									: ''}
							{:else}
								Keep the installed version
							{/if}
						</span>
					</SelectTrigger>
					<SelectContent>
						{#if !currentVersionId}
							<SelectItem value="">Keep the installed version</SelectItem>
						{/if}
						{#each versions as version, i (version.id)}
							<SelectItem value={version.id}>
								{version.displayName || version.versionNumber}
								{#if i === 0}
									<Badge variant="secondary" class="ml-2 text-xs">newest</Badge>
								{/if}
								{#if version.id === currentVersionId}
									<Badge variant="outline" class="ml-2 text-xs">current</Badge>
								{/if}
								{#if version.releaseType && version.releaseType !== 'release'}
									<Badge variant="outline" class="ml-2 text-xs">{version.releaseType}</Badge>
								{/if}
							</SelectItem>
						{/each}
					</SelectContent>
				</Select>
				<p class="text-xs text-muted-foreground">
					Turn auto-update off to pick any version: newer to upgrade, older to downgrade.
				</p>
			</div>

			{#if downgradeWarning}
				<Alert class="border-warning/50 bg-warning/10">
					<AlertTriangle class="text-warning h-4 w-4" />
					<AlertDescription class="text-xs">
						This is an older version than the one installed. Downgrading can break or corrupt a
						world. Take a backup first.
					</AlertDescription>
				</Alert>
			{/if}

			{#if !isStopped && isDirty}
				<p class="text-xs text-muted-foreground">
					Saving will recreate the server container. A running server is restarted to apply the
					change.
				</p>
			{/if}

			<div class="flex justify-end">
				<Button onclick={handleSave} disabled={!isDirty || saving} size="sm" class="min-w-[120px]">
					{#if saving}
						<Loader2 class="mr-2 h-4 w-4 animate-spin" />
					{:else}
						<Save class="mr-2 h-4 w-4" />
					{/if}
					Apply
				</Button>
			</div>
		{/if}
	</div>
{/if}
