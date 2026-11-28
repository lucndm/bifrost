import type { TreeRoute } from "./constants";

export const POSITIONS_COOKIE = "bf-routing-tree-positions";

export interface PositionCookie {
	fingerprint: string;
	positions: Record<string, { x: number; y: number }>;
	viewport?: { x: number; y: number; zoom: number };
}

/** Changes whenever a router is added, deleted, or edited in anything the tree draws. */
export function computeFingerprint(rules: TreeRoute[]): string {
	return rules
		.map((r) => JSON.stringify([r.id, r.cel_expression, r.scope, r.scope_id, r.priority, r.enabled, r.chain, r.targets]))
		.sort()
		.join("|");
}