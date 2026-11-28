import type { ModelRouter } from "@/lib/types/complexityRouter";
import { describe, expect, it } from "vitest";
import {
	conditionalRouterFallbacks,
	conditionalRouterForm,
	conditionalRouterRouting,
	conditionalRouterTargets,
	validateConditionalRouter,
} from "./conditionalRouter";

const t = ((key: string) => key) as never;

// A router made from the routing rule "EU to Azure": team scope, a header
// condition, two weighted targets with a key pin and a first-token deadline,
// and a fallback chain on the router.
const router: Pick<ModelRouter, "routing" | "targets" | "fallbacks"> = {
	routing: {
		enabled: true,
		chain: true,
		scope: "team",
		scope_id: "team-platform",
		priority: 4,
		cel_expression: 'headers["x-env"] == "prod"',
	},
	targets: [
		{ provider: "azure", model: "gpt-4o", key_id: "key-eu", weight: 0.7, ttft_timeout_ms: 1500 },
		{ provider: "openai", model: "gpt-4o", weight: 0.3, ttft_timeout_ms: 1500 },
	],
	fallbacks: ["anthropic/claude-sonnet", { provider: "openai", model: "gpt-4o-mini", key_id: "key-backup" }],
};

describe("conditionalRouterForm", () => {
	it("fills the form from a saved router", () => {
		const form = conditionalRouterForm(router);
		expect(form).toMatchObject({ enabled: true, chain: true, scope: "team", scope_id: "team-platform", priority: "4", ttft: "1500" });
		expect(form.targets.map((target) => [target.provider, target.model, target.key_id, target.weight])).toEqual([
			["azure", "gpt-4o", "key-eu", 0.7],
			["openai", "gpt-4o", "", 0.3],
		]);
		expect(form.fallbacks).toEqual([
			{ provider: "anthropic", model: "claude-sonnet", key_id: "" },
			{ provider: "openai", model: "gpt-4o-mini", key_id: "key-backup" },
		]);
	});

	it("starts a new router global, on, not chained, with one target and no priority", () => {
		const form = conditionalRouterForm();
		expect(form).toMatchObject({ enabled: true, chain: false, scope: "global", scope_id: "", priority: "", ttft: "" });
		expect(form.targets).toHaveLength(1);
		expect(form.fallbacks).toEqual([]);
	});
});

describe("conditionalRouter payloads", () => {
	it("round-trips a saved router unchanged", () => {
		const form = conditionalRouterForm(router);
		expect(conditionalRouterTargets(form, form.ttft, false)).toEqual(router.targets);
		expect(conditionalRouterFallbacks(form)).toEqual(router.fallbacks);
		expect(
			conditionalRouterRouting(form, {
				mode: "cel",
				celExpression: router.routing.cel_expression!,
				query: { combinator: "and", rules: [] },
			}),
		).toEqual({
			enabled: true,
			chain: true,
			scope: "team",
			scope_id: "team-platform",
			priority: 4,
			cel_expression: 'headers["x-env"] == "prod"',
			query: undefined,
		});
	});

	it("applies an edited deadline to every target, and 0 turns it off", () => {
		const form = { ...conditionalRouterForm(router), ttft: "800" };
		expect(conditionalRouterTargets(form, "1500", true).map((target) => target.ttft_timeout_ms)).toEqual([800, 800]);
		const cleared = { ...form, ttft: "" };
		expect(conditionalRouterTargets(cleared, "1500", true).map((target) => target.ttft_timeout_ms)).toEqual([undefined, undefined]);
	});

	it("leaves out a fallback with no provider, and a global router's scope id", () => {
		const form = { ...conditionalRouterForm(), fallbacks: [{ provider: "", model: "x", key_id: "" }] };
		expect(conditionalRouterFallbacks(form)).toEqual([]);
		const routing = conditionalRouterRouting(form, { mode: "builder", celExpression: "", query: { combinator: "and", rules: [] } });
		expect(routing.scope_id).toBeUndefined();
		expect(routing).not.toHaveProperty("priority");
	});

	it("keeps a target that names neither provider nor model: the request's own", () => {
		const form = { ...conditionalRouterForm(), targets: [{ provider: "", model: "", key_id: "", weight: 1 }] };
		expect(conditionalRouterTargets(form, "", true)).toEqual([{ provider: undefined, model: undefined, key_id: undefined, weight: 1 }]);
	});
});

describe("validateConditionalRouter", () => {
	it("accepts a valid router", () => {
		expect(validateConditionalRouter(conditionalRouterForm(router), t)).toEqual({});
	});

	it("checks the scope entity, priority, weights and deadline as the gateway does", () => {
		const form = conditionalRouterForm(router);
		expect(validateConditionalRouter({ ...form, scope_id: " " }, t)).toHaveProperty("scope_id");
		expect(validateConditionalRouter({ ...form, priority: "-1" }, t)).toHaveProperty("priority");
		expect(validateConditionalRouter({ ...form, priority: "1500" }, t)).toEqual({});
		expect(validateConditionalRouter({ ...form, targets: [] }, t)).toHaveProperty("targets");
		expect(validateConditionalRouter({ ...form, targets: [{ ...form.targets[0], weight: 0.5 }] }, t)).toHaveProperty("targets");
		expect(validateConditionalRouter({ ...form, ttft: "999999" }, t)).toHaveProperty("ttft");
	});
});