import type { WidgetApi } from '@edgestation/sdk';

/** Where the Crosstalk helper listens. Keep it in step with defaultPort in helper/main.go. */
export const HELPER = 'http://127.0.0.1:47615';

export interface Member {
	id: string;
	name: string;
	avatar: string;
	speaking: boolean;
	muted: boolean;
	deafened: boolean;
	/** 0 to 200, as only you hear them. */
	volume: number;
	localMute: boolean;
	self: boolean;
}

export interface VoiceState {
	version: number;
	helper: string;
	status: 'no_discord' | 'needs_setup' | 'authorizing' | 'ready' | 'error';
	error?: string;
	user?: string;
	mute: boolean;
	deaf: boolean;
	channel: { id: string; name: string; server: string } | null;
	members: Member[];
	clientId?: string;
}

export type Action =
	| { op: 'mute' | 'deaf'; value: boolean }
	| { op: 'userVolume'; userId: string; volume: number }
	| { op: 'userMute'; userId: string; value: boolean }
	| { op: 'leave' }
	| { op: 'reauthorize' };

// The helper answers only requests with this header, which web pages can't send to it.
const headers = { 'X-Crosstalk': '1', 'Content-Type': 'application/json' };

/** Waits for the next change after `version`, or about 20 seconds. */
export async function poll(api: WidgetApi, version: number): Promise<VoiceState> {
	const res = await api.fetch(`${HELPER}/state?v=${version}`, { headers });
	if (!res.ok) throw new Error(`helper answered ${res.status}`);
	return res.json();
}

export async function post(api: WidgetApi, path: '/setup' | '/action', body: unknown): Promise<void> {
	const res = await api.fetch(`${HELPER}${path}`, { method: 'POST', headers, body: JSON.stringify(body) });
	if (!res.ok) {
		const e = await res.json().catch(() => null);
		throw new Error(e?.error ?? `helper answered ${res.status}`);
	}
}

/** The grid cells a widget of `w` x `h` pixels covers on EdgeStation's default page. */
export function cells(w: number, h: number) {
	// A cell on the Xeneon Edge is about 306 x 342 with 12 px gaps.
	const cols = Math.max(1, Math.round((w + 12) / 318));
	const rows = Math.max(1, Math.round((h + 12) / 354));
	return { cols, rows };
}

const PALETTE = ['#7FB4FF', '#3DDC97', '#F5C26B', '#E59BFF', '#FF9E7A', '#8FE3F0', '#B8A6FF'];

/** A steady color for someone without a picture. */
export function colorOf(id: string) {
	let h = 0;
	for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
	return PALETTE[h % PALETTE.length];
}
