import { describe, expect, it } from "vitest";
import {
	buildCreateSourceFields,
	buildStarlarkUpdateFields,
	compactStarlarkLimits,
	isScriptRejection,
	isValidStarlarkPath,
	MAX_STARLARK_SOURCE_BYTES,
	pluginKind,
	readStarlarkFile,
	STARLARK_LIMIT_FIELDS,
	STARLARK_STARTER_SCRIPT,
	validatePluginSource,
	validateStarlarkLimits,
	type PluginSourceValues,
} from "./starlarkSourceFragment.utils";

const values = (overrides: Partial<PluginSourceValues> = {}): PluginSourceValues => ({
	type: "starlark",
	sourceMode: "inline",
	path: "",
	source: STARLARK_STARTER_SCRIPT,
	sha256: "",
	starlarkLimits: undefined,
	...overrides,
});

describe("validatePluginSource", () => {
	it("keeps the Go plugin path rules", () => {
		expect(validatePluginSource(values({ type: "go", path: "" }))).toEqual({ field: "path", error: "pathRequired" });
		expect(validatePluginSource(values({ type: "go", path: "plugin.so" }))).toEqual({ field: "path", error: "pathInvalid" });
		expect(validatePluginSource(values({ type: "go", path: "/opt/plugin.so" }))).toBeNull();
		expect(validatePluginSource(values({ type: "go", path: "https://example.com/plugin.so" }))).toBeNull();
	});

	it("needs a script within the size cap for inline source", () => {
		expect(validatePluginSource(values({ source: "  \n" }))).toEqual({ field: "source", error: "sourceRequired" });
		expect(validatePluginSource(values({ source: "#".repeat(MAX_STARLARK_SOURCE_BYTES + 1) }))).toEqual({
			field: "source",
			error: "sourceTooLarge",
		});
		expect(validatePluginSource(values())).toBeNull();
	});

	it("needs a .star path or a URL, and a 64-hex sha256 when one is given", () => {
		const path = (p: string, sha256 = "") => validatePluginSource(values({ sourceMode: "path", path: p, sha256 }));
		expect(path("")).toEqual({ field: "path", error: "pathRequired" });
		expect(path("/opt/guard.py")).toEqual({ field: "path", error: "starlarkPathInvalid" });
		expect(path("guard.star")).toEqual({ field: "path", error: "starlarkPathInvalid" });
		expect(path("/opt/guard.star")).toBeNull();
		expect(path("https://plugins.example.com/guard.star")).toBeNull();
		expect(path("/opt/guard.star", "abc")).toEqual({ field: "sha256", error: "sha256Invalid" });
		expect(path("/opt/guard.star", "A".repeat(64))).toBeNull();
	});
});

describe("isValidStarlarkPath", () => {
	it("trims before checking", () => {
		expect(isValidStarlarkPath("  /opt/guard.star  ")).toBe(true);
	});
});

describe("buildCreateSourceFields", () => {
	it("sends only the path for a Go plugin", () => {
		expect(buildCreateSourceFields(values({ type: "go", path: " /opt/p.so ", starlarkLimits: { max_steps: 5 } }))).toEqual({
			path: "/opt/p.so",
		});
	});

	it("sends the script, never a path, for inline source", () => {
		expect(buildCreateSourceFields(values({ path: "/stale.star", sha256: "a".repeat(64) }))).toEqual({
			type: "starlark",
			source: STARLARK_STARTER_SCRIPT,
		});
	});

	it("sends the path with a lowercased pin and only non-default limits", () => {
		expect(
			buildCreateSourceFields(
				values({
					sourceMode: "path",
					path: "/opt/g.star",
					sha256: "AB".repeat(32),
					starlarkLimits: { max_steps: 5000, max_memory_bytes: 0 },
				}),
			),
		).toEqual({ type: "starlark", path: "/opt/g.star", sha256: "ab".repeat(32), starlark_limits: { max_steps: 5000 } });
		expect(buildCreateSourceFields(values({ sourceMode: "path", path: "/opt/g.star" }))).toEqual({ type: "starlark", path: "/opt/g.star" });
	});
});

describe("buildStarlarkUpdateFields", () => {
	it("sends no code fields when only the toggle or config changed", () => {
		expect(buildStarlarkUpdateFields(values({ sourceMode: "path", path: "/opt/g.star" }), {})).toEqual({});
	});

	it("sends the edited script", () => {
		expect(buildStarlarkUpdateFields(values({ source: "x = 1\n" }), { source: true })).toEqual({ type: "starlark", source: "x = 1\n" });
	});

	it("sends an emptied pin so the gateway clears it", () => {
		expect(buildStarlarkUpdateFields(values({ sourceMode: "path", path: "/opt/g.star", sha256: "" }), { sha256: true })).toEqual({
			type: "starlark",
			path: "/opt/g.star",
			sha256: "",
		});
	});

	it("sends {} when the limits are set back to the defaults", () => {
		expect(buildStarlarkUpdateFields(values({ starlarkLimits: { max_steps: 0 } }), { starlarkLimits: true })).toEqual({
			type: "starlark",
			starlark_limits: {},
		});
	});
});

describe("limits", () => {
	it("shows the four per-call limits with code mode's defaults", () => {
		expect(STARLARK_LIMIT_FIELDS.map((f) => [f.key, f.defaultValue])).toEqual([
			["max_steps", 1000000],
			["max_memory_bytes", 67108864],
			["max_value_bytes", 1048576],
			["max_nesting_depth", 64],
		]);
	});

	it("drops default limits and validates like code mode", () => {
		expect(compactStarlarkLimits({ max_steps: 0 })).toBeUndefined();
		expect(validateStarlarkLimits({ max_value_bytes: 10 })).not.toBeNull();
		expect(validateStarlarkLimits({ max_nesting_depth: 2000 })).not.toBeNull();
		expect(validateStarlarkLimits({ max_steps: 100 })).toBeNull();
	});
});

describe("pluginKind", () => {
	it("reads the stored type, else infers it from the source", () => {
		expect(pluginKind({ type: "starlark" })).toBe("starlark");
		expect(pluginKind({ source: "x = 1" })).toBe("starlark");
		expect(pluginKind({})).toBe("go");
	});
});

describe("readStarlarkFile", () => {
	it("reads a .star file and refuses other or oversized files", async () => {
		expect(await readStarlarkFile(new File(["x = 1\n"], "guard.star"))).toEqual({ text: "x = 1\n" });
		expect(await readStarlarkFile(new File(["x"], "guard.py"))).toEqual({ error: "notStarFile" });
		expect(await readStarlarkFile(new File(["#".repeat(MAX_STARLARK_SOURCE_BYTES + 1)], "big.star"))).toEqual({ error: "sourceTooLarge" });
	});
});

describe("isScriptRejection", () => {
	it("matches only a 400 about the plugin's code", () => {
		expect(isScriptRejection({ status: 400 }, "Invalid plugin: guard.star:2:1: got newline")).toBe(true);
		expect(isScriptRejection({ status: 400 }, "Invalid plugin configuration: bad")).toBe(false);
		expect(isScriptRejection({ status: 409 }, "Invalid plugin: x")).toBe(false);
	});
});