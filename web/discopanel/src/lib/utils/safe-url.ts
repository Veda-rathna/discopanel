/**
 * Returns the URL only if it is an absolute http(s) URL, otherwise undefined.
 * Use for links whose target comes from external data (modpack metadata,
 * module templates) so a `javascript:` or `data:` URL can never be rendered
 * as a clickable link.
 */
export function safeExternalUrl(url: string | undefined | null): string | undefined {
	if (!url) return undefined;
	try {
		const parsed = new URL(url);
		return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.href : undefined;
	} catch {
		return undefined;
	}
}
