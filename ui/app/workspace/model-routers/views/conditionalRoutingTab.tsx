import { Button } from "@/components/ui/button";
import { getErrorMessage } from "@/lib/store";
import { useSetModelRouterRoutingMutation, useSetModelRouterTargetsMutation } from "@/lib/store/apis/governanceApi";
import type { ModelRouter } from "@/lib/types/complexityRouter";
import { validateRateLimitAndBudgetRules, validateRoutingRules } from "@/lib/utils/celConverterRouting";
import { normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { LoaderCircle, Save } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
	type ConditionalRouterCondition,
	type ConditionalRouterForm,
	conditionalRouterFallbacks,
	conditionalRouterForm,
	conditionalRouterRouting,
	conditionalRouterTargets,
	validateConditionalRouter,
} from "./conditionalRouter";
import { ConditionalRouterFields } from "./conditionalRouterForm";
import { initialConditionMode } from "./formParts";

// savedCondition is the condition a saved router opens with.
const savedCondition = (router: ModelRouter): ConditionalRouterCondition => ({
	mode: initialConditionMode(router.routing),
	celExpression: router.routing.cel_expression ?? "",
	query: normalizeRoutingRuleGroupQuery(router.routing.query),
});

interface ConditionalRoutingTabProps {
	router: ModelRouter;
	canUpdate: boolean;
}

// ConditionalRoutingTab is a conditional router's whole configuration on one
// page, as a routing rule's sheet was: which requests it takes and where they
// go. A save sends the routing on its endpoint, then the targets and the
// fallback chain together on theirs, so a taken priority or a bad condition is
// refused before the targets change. Remount it (by key) to start over from
// the saved router.
export function ConditionalRoutingTab({ router, canUpdate }: ConditionalRoutingTabProps) {
	const { t } = useTranslation("models");
	const { t: tc } = useTranslation("common");
	const { t: tcpx } = useTranslation("models", { keyPrefix: "routing.complexityUi" });
	const { t: tcr } = useTranslation("models", { keyPrefix: "routing.modelRouters.conditional" });
	const [setRouting] = useSetModelRouterRoutingMutation();
	const [setTargets] = useSetModelRouterTargetsMutation();
	const [opened] = useState(router);
	const initialForm = useMemo(() => conditionalRouterForm(opened), [opened]);
	const [initialCondition] = useState(() => savedCondition(opened));
	const [form, setForm] = useState<ConditionalRouterForm>(initialForm);
	const [condition, setCondition] = useState<ConditionalRouterCondition>(initialCondition);
	const [ttftEdited, setTTFTEdited] = useState(false);
	const [errors, setErrors] = useState<ReturnType<typeof validateConditionalRouter>>({});
	const [celError, setCelError] = useState<string | null>(null);
	const [isSaving, setIsSaving] = useState(false);
	// Remounting the fields resets the condition builder to the saved condition.
	const [fieldsKey, setFieldsKey] = useState(0);

	const dirty =
		JSON.stringify(form) !== JSON.stringify(initialForm) ||
		condition.mode !== initialCondition.mode ||
		condition.celExpression.trim() !== initialCondition.celExpression.trim();

	const discard = () => {
		setForm(initialForm);
		setCondition(initialCondition);
		setTTFTEdited(false);
		setErrors({});
		setCelError(null);
		setFieldsKey((key) => key + 1);
	};

	const save = async () => {
		const checked = validateConditionalRouter(form, t);
		setErrors(checked);
		setCelError(null);
		if (Object.keys(checked).length > 0) return;
		// Builder-only checks read the visual query; a typed CEL expression is
		// checked by the gateway on save.
		if (condition.mode === "builder") {
			const regexErrors = validateRoutingRules(condition.query);
			if (regexErrors.length > 0) return void toast.error(t("routing.invalidRegex", { errors: regexErrors.join("\n") }));
			const ruleErrors = validateRateLimitAndBudgetRules(condition.query);
			if (ruleErrors.length > 0) return void toast.error(t("routing.invalidRuleConfig", { errors: ruleErrors.join("\n") }));
		}
		setIsSaving(true);
		try {
			try {
				await setRouting({ id: router.id, routing: conditionalRouterRouting(form, condition) }).unwrap();
			} catch (err) {
				const message = getErrorMessage(err);
				if (condition.mode === "cel" && /cel expression/i.test(message)) setCelError(message);
				else if (/priority/i.test(message)) setErrors({ priority: message });
				else toast.error(message);
				return;
			}
			await setTargets({
				id: router.id,
				targets: conditionalRouterTargets(form, initialForm.ttft, ttftEdited),
				fallbacks: conditionalRouterFallbacks(form),
			}).unwrap();
			toast.success(tcr("saved"), { position: "top-right" });
		} catch (err) {
			toast.error(tcr("saveFailed", { error: getErrorMessage(err) }));
		} finally {
			setIsSaving(false);
		}
	};

	return (
		<div className="flex min-h-0 grow flex-col" data-testid="model-router-conditional-routing">
			<div className="custom-scrollbar min-h-0 flex-1 overflow-y-auto pr-1 pb-6">
				<p className="text-muted-foreground mb-4 text-sm">{tcr("routingDescription")}</p>
				<ConditionalRouterFields
					key={fieldsKey}
					form={form}
					onChange={setForm}
					condition={condition}
					onConditionChange={setCondition}
					initialCondition={initialCondition}
					errors={errors}
					celError={celError}
					onTTFTEdited={() => setTTFTEdited(true)}
					disabled={!canUpdate || isSaving}
				/>
			</div>
			<div className="flex flex-wrap items-center justify-end gap-2.5 border-t pt-4">
				<Button
					type="button"
					variant="outline"
					size="sm"
					onClick={discard}
					disabled={!dirty || isSaving}
					data-testid="model-router-conditional-discard-button"
				>
					{tcpx("discardChanges")}
				</Button>
				<Button
					type="button"
					size="sm"
					onClick={() => void save()}
					disabled={!canUpdate || !dirty || isSaving}
					data-testid="model-router-conditional-save-button"
				>
					{isSaving ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
					{tc("save")}
				</Button>
			</div>
		</div>
	);
}