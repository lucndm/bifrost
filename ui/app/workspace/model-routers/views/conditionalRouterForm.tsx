import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { ProviderSelectorOption } from "@/components/ui/providerSelector";
import { Separator } from "@/components/ui/separator";
import { Switch } from "@/components/ui/switch";
import { resolveProviderIconKey } from "@/lib/constants/icons";
import { getProviderLabel } from "@/lib/constants/logs";
import { useGetAllKeysQuery, useGetProvidersQuery } from "@/lib/store/apis/providersApi";
import {
	DEFAULT_ROUTING_FALLBACK,
	DEFAULT_ROUTING_TARGET,
	RoutingFallbackFormData,
	RoutingRuleScope,
	RoutingTargetFormData,
} from "@/lib/types/routingRules";
import { parseTTFTTimeoutInput } from "@/lib/utils/routingRules";
import { Plus } from "lucide-react";
import { useCallback, useMemo } from "react";
import { Trans, useTranslation } from "react-i18next";
import type { RuleGroupType } from "react-querybuilder";
import type { ConditionalRouterCondition, ConditionalRouterForm } from "./conditionalRouter";
import { ConditionBuilder, FallbackRow, ScopeEntityField, ScopeSelect, TargetRow } from "./formParts";

interface ConditionalRouterFieldsProps {
	form: ConditionalRouterForm;
	onChange: (update: (form: ConditionalRouterForm) => ConditionalRouterForm) => void;
	condition: ConditionalRouterCondition;
	onConditionChange: (update: (condition: ConditionalRouterCondition) => ConditionalRouterCondition) => void;
	// The condition the builder opens with; the builder keeps its own state after that.
	initialCondition: ConditionalRouterCondition;
	errors: Partial<Record<"scope_id" | "priority" | "targets" | "ttft", string>>;
	celError?: string | null;
	onTTFTEdited?: () => void;
	disabled?: boolean;
}

// ConditionalRouterFields edits everything a conditional router routes on, laid
// out as the routing rule sheet was: on or off, chaining, scope and priority, the
// condition, the targets and their weights, the fallbacks, and the first-token
// cutoff. The wizard's last step and the router's Routing tab both use it, and
// each saves it its own way.
export function ConditionalRouterFields({
	form,
	onChange,
	condition,
	onConditionChange,
	initialCondition,
	errors,
	celError,
	onTTFTEdited,
	disabled,
}: ConditionalRouterFieldsProps) {
	const { t } = useTranslation("models");
	const { t: tcr } = useTranslation("models", { keyPrefix: "routing.modelRouters.conditional" });
	const { data: providersData = [] } = useGetProvidersQuery();
	const { data: allKeys = [] } = useGetAllKeysQuery();

	// The selectors list configured providers themselves; these are the extras a
	// target or fallback still names after its provider was deleted.
	const configured = useMemo(() => new Set<string>(providersData.map((provider) => provider.name)), [providersData]);
	const referencedProviderOptions = useMemo<ProviderSelectorOption[]>(() => {
		const named = new Set<string>([
			...form.targets.map((target) => target.provider).filter(Boolean),
			...form.fallbacks.map((fallback) => fallback.provider).filter(Boolean),
		]);
		return Array.from(named)
			.filter((name) => !configured.has(name))
			.map((name) => ({ value: name, label: getProviderLabel(name), iconKey: resolveProviderIconKey(name) }));
	}, [form.targets, form.fallbacks, configured]);
	const availableProviders = useMemo(() => Array.from(configured), [configured]);

	const set = <K extends keyof ConditionalRouterForm>(key: K, value: ConditionalRouterForm[K]) =>
		onChange((current) => ({ ...current, [key]: value }));
	const updateTarget = (index: number, field: keyof RoutingTargetFormData, value: string | number) =>
		onChange((current) => ({
			...current,
			targets: current.targets.map((target, i) => (i === index ? { ...target, [field]: value } : target)),
		}));
	const addTarget = () =>
		onChange((current) => {
			const remaining = 1 - current.targets.reduce((sum, target) => sum + (target.weight || 0), 0);
			return {
				...current,
				targets: [...current.targets, { ...DEFAULT_ROUTING_TARGET, weight: Math.max(0, parseFloat(remaining.toFixed(4))) }],
			};
		});
	const updateFallback = (index: number, changes: Partial<RoutingFallbackFormData>) =>
		onChange((current) => ({
			...current,
			fallbacks: current.fallbacks.map((fallback, i) => (i === index ? { ...fallback, ...changes } : fallback)),
		}));
	const handleQueryChange = useCallback(
		(celExpression: string, query: RuleGroupType) => onConditionChange((current) => ({ ...current, celExpression, query })),
		[onConditionChange],
	);

	const totalWeight = form.targets.reduce((sum, target) => sum + (target.weight || 0), 0);
	const ttftActive = typeof parseTTFTTimeoutInput(form.ttft) === "number";
	const hasFallback = form.fallbacks.some((fallback) => fallback.provider.trim());

	return (
		<fieldset disabled={disabled} className="m-0 flex min-w-0 flex-col gap-6 border-0 p-0" data-testid="conditional-router-fields">
			<div className="flex items-center justify-between rounded-lg border p-4">
				<div className="space-y-0.5">
					<Label htmlFor="conditional-router-enabled">{tcr("enabledLabel")}</Label>
					<p className="text-muted-foreground text-sm">{tcr("enabledHelp")}</p>
				</div>
				<Switch
					id="conditional-router-enabled"
					checked={form.enabled}
					onCheckedChange={(checked) => set("enabled", checked)}
					data-testid="conditional-router-enabled-switch"
				/>
			</div>

			<div className="flex items-center justify-between rounded-lg border p-4">
				<div className="space-y-0.5">
					<Label htmlFor="conditional-router-chain">{tcr("chainLabel")}</Label>
					<p className="text-muted-foreground text-sm">{tcr("chainHelp")}</p>
				</div>
				<Switch
					id="conditional-router-chain"
					checked={form.chain}
					onCheckedChange={(checked) => set("chain", checked)}
					data-testid="conditional-router-chain-switch"
				/>
			</div>

			<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
				<ScopeSelect
					id="conditional-router-scope"
					value={form.scope}
					onChange={(scope) => onChange((current) => ({ ...current, scope, scope_id: "" }))}
					testId="conditional-router-scope-select"
				/>
				<div className="space-y-3">
					<Label htmlFor="conditional-router-priority">{t("routing.priority")}</Label>
					<Input
						id="conditional-router-priority"
						type="number"
						min={0}
						value={form.priority}
						placeholder={tcr("priorityPlaceholder")}
						onChange={(event) => set("priority", event.target.value)}
						data-testid="conditional-router-priority-input"
					/>
					<p className="text-muted-foreground text-xs">{tcr("priorityHelp")}</p>
					{errors.priority && (
						<p className="text-destructive text-sm" data-testid="conditional-router-priority-error">
							{errors.priority}
						</p>
					)}
				</div>
			</div>

			{form.scope !== RoutingRuleScope.Global && (
				<ScopeEntityField
					scope={form.scope}
					value={form.scope_id}
					onChange={(scopeID) => set("scope_id", scopeID)}
					error={errors.scope_id}
					userInputTestId="conditional-router-scope-user-input"
				/>
			)}

			<Separator />

			<div className="space-y-3">
				<Label>{t("routing.ruleBuilder")}</Label>
				<p className="text-muted-foreground text-sm">{tcr("conditionHelp")}</p>
				<ConditionBuilder
					initialQuery={initialCondition.query}
					onChange={handleQueryChange}
					providers={availableProviders}
					models={[]}
					allowCustomModels
					allowCelMode
					initialMode={initialCondition.mode}
					initialCel={initialCondition.celExpression}
					onModeChange={(mode) => onConditionChange((current) => ({ ...current, mode }))}
					celError={celError}
				/>
				<p className="text-muted-foreground text-xs">
					<Trans i18nKey="routing.governanceNote" ns="models" components={{ strong: <strong /> }} />
				</p>
			</div>

			<Separator />

			<div className="space-y-3">
				<div className="flex items-center justify-between">
					<div>
						<Label>{t("routing.routingTargets")}</Label>
						<p className="text-muted-foreground mt-0.5 text-xs">{t("routing.routingTargetsHelp")}</p>
					</div>
					<Button
						type="button"
						variant="outline"
						size="sm"
						onClick={addTarget}
						className="shrink-0 gap-2"
						data-testid="conditional-router-target-add"
					>
						<Plus className="h-4 w-4" />
						{t("routing.addTarget")}
					</Button>
				</div>
				<div className="space-y-3">
					{form.targets.map((target, index) => (
						<TargetRow
							// Rows have no identity of their own; a removal re-renders those after it.
							key={index}
							target={target}
							index={index}
							idPrefix={`conditional-router-target-${index}`}
							referencedProviderOptions={referencedProviderOptions}
							allKeys={allKeys}
							showRemove={form.targets.length > 1}
							onUpdate={updateTarget}
							onRemove={(removed) => onChange((current) => ({ ...current, targets: current.targets.filter((_, i) => i !== removed) }))}
						/>
					))}
				</div>
				<div
					className={`flex items-center justify-end gap-2 text-xs font-medium ${Math.abs(totalWeight - 1) > 0.001 ? "text-destructive" : "text-muted-foreground"}`}
				>
					{t("routing.totalWeight", { total: totalWeight.toFixed(4) })}
					{Math.abs(totalWeight - 1) > 0.001 && <span>{t("routing.mustEqualOne")}</span>}
				</div>
				{errors.targets && (
					<p className="text-destructive text-sm" data-testid="conditional-router-targets-error">
						{errors.targets}
					</p>
				)}
			</div>

			<div className="space-y-3">
				<div className="flex items-center justify-between">
					<div>
						<Label>{t("routing.fallbacks")}</Label>
						<p className="text-muted-foreground mt-0.5 text-xs">{t("routing.fallbacksHelp")}</p>
					</div>
					<Button
						type="button"
						variant="outline"
						size="sm"
						onClick={() => onChange((current) => ({ ...current, fallbacks: [...current.fallbacks, { ...DEFAULT_ROUTING_FALLBACK }] }))}
						className="gap-2"
						data-testid="conditional-router-fallback-add"
					>
						<Plus className="h-4 w-4" />
						{t("routing.addFallback")}
					</Button>
				</div>
				<div className="space-y-2">
					{form.fallbacks.length === 0 ? (
						<p className="text-muted-foreground text-sm">{t("routing.noFallbacks")}</p>
					) : (
						form.fallbacks.map((fallback, index) => (
							<FallbackRow
								key={index}
								fallback={fallback}
								index={index}
								idPrefix={`conditional-router-fallback-${index}`}
								referencedProviderOptions={referencedProviderOptions}
								allKeys={allKeys}
								onUpdate={updateFallback}
								onRemove={(removed) =>
									onChange((current) => ({ ...current, fallbacks: current.fallbacks.filter((_, i) => i !== removed) }))
								}
							/>
						))
					)}
				</div>
				<p className="text-muted-foreground text-xs">{t("routing.fallbacksOrder")}</p>
			</div>

			<div className="space-y-3">
				<Label htmlFor="conditional-router-ttft">{t("routing.ttftCutoffMs")}</Label>
				<Input
					id="conditional-router-ttft"
					type="text"
					inputMode="numeric"
					placeholder={t("routing.off")}
					value={form.ttft}
					onChange={(event) => {
						set("ttft", event.target.value);
						onTTFTEdited?.();
					}}
					aria-invalid={errors.ttft ? true : undefined}
					data-testid="conditional-router-ttft-input"
				/>
				<p className="text-muted-foreground text-xs">{t("routing.ttftHelp")}</p>
				{errors.ttft && (
					<p className="text-destructive text-sm" data-testid="conditional-router-ttft-error">
						{errors.ttft}
					</p>
				)}
				{!errors.ttft && ttftActive && !hasFallback && (
					<p className="text-sm text-amber-600 dark:text-amber-500" data-testid="conditional-router-ttft-no-fallback-warning">
						{tcr("ttftNoFallbackWarning")}
					</p>
				)}
			</div>
		</fieldset>
	);
}