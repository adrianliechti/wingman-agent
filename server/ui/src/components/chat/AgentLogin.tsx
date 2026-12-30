import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Loader2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { loginAgent, missingLogin } from "../../api/agents";
import { queryKeys } from "../../api/query";
import type { LoginMethod } from "../../state/sessionStore";
import { formatAgentName } from "../../utils/agents";
import { errorText } from "../../utils/errorText";
import { AgentIcon } from "../AgentIcon";

const buttonClass =
	"inline-flex min-h-7 items-center rounded-lg px-3 whitespace-nowrap pointer-coarse:min-h-11";

/** The bar over a chat whose agent needs a sign-in: before the first message
 * if the agent knows that it is signed out, else once a turn fails. */
export function AgentLogin({
	agent,
	refused,
	onDismiss,
}: {
	agent: string;
	/** The sign-ins offered for a turn that failed for want of one. */
	refused?: LoginMethod[];
	/** Dismisses the failed turn's error. */
	onDismiss?: () => void;
}) {
	const [dismissed, setDismissed] = useState(false);
	const controller = useRef<AbortController | null>(null);
	const client = useQueryClient();
	const { data } = useQuery({
		queryKey: queryKeys.missingLogin(agent),
		queryFn: ({ signal }) => missingLogin(agent, signal),
		// The user can also sign in or out in a terminal.
		staleTime: 0,
	});
	const login = useMutation({
		mutationFn: (method: string) => {
			controller.current = new AbortController();
			return loginAgent(agent, method, controller.current.signal);
		},
		onSuccess: () => client.setQueryData(queryKeys.missingLogin(agent), []),
	});
	const { isPending: pending, isSuccess, reset } = login;
	// Nothing could cancel a sign-in whose bar is gone.
	useEffect(() => () => controller.current?.abort(), []);
	// The next turn can need another sign-in.
	useEffect(() => {
		if (isSuccess && !refused) reset();
	}, [isSuccess, refused, reset]);

	const methods = refused ?? (dismissed ? [] : (data ?? []));
	if (!pending && !methods.length) return null;

	const name = formatAgentName(agent);
	const done = isSuccess && !!refused;
	const error =
		login.error && login.error.name !== "AbortError" ? login.error : null;
	let text = `You are signed out of ${name}`;
	if (done) text = `Signed in to ${name}. Send your message again.`;
	else if (pending) text = "Finish signing in in your browser";
	else if (error) text = errorText(error);
	else if (refused)
		text = `Your last message was not answered. Sign in to ${name}, then send it again.`;

	return (
		<section
			aria-label={`${name} sign-in`}
			className="flex shrink-0 flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-border bg-bg-surface px-3.5 py-2 text-[13px] text-fg"
		>
			{done ? (
				<Check size={16} className="shrink-0 text-success" aria-hidden="true" />
			) : pending ? (
				<Loader2
					size={16}
					className="shrink-0 animate-spin"
					aria-hidden="true"
				/>
			) : (
				<AgentIcon id={agent} size={16} className="shrink-0" />
			)}
			<span
				role={error ? "alert" : "status"}
				className={`min-w-40 flex-1 wrap-anywhere ${error ? "text-danger" : ""}`}
			>
				{text}
			</span>
			<div className="flex flex-wrap items-center gap-2">
				{pending ? (
					<button
						type="button"
						className={`${buttonClass} text-fg-muted hover:bg-bg-hover hover:text-fg`}
						onClick={() => controller.current?.abort()}
					>
						Cancel
					</button>
				) : (
					<>
						{!done &&
							methods.map((method, index) => (
								<button
									key={method.id}
									type="button"
									className={`${buttonClass} ${index ? "border border-border-strong hover:bg-bg-hover" : "bg-fg text-bg hover:bg-fg-muted"}`}
									aria-label={`Sign in with ${method.name}`}
									title="Opens the browser on the computer that runs Wingman"
									onClick={() => login.mutate(method.id)}
								>
									{methods.length === 1
										? `Sign in with ${method.name}`
										: method.name}
								</button>
							))}
						<button
							type="button"
							className="inline-flex size-7 items-center justify-center rounded-lg text-fg-dim hover:bg-bg-hover hover:text-fg pointer-coarse:size-11"
							aria-label="Dismiss sign-in"
							onClick={() => {
								setDismissed(true);
								if (refused) onDismiss?.();
							}}
						>
							<X size={15} aria-hidden="true" />
						</button>
					</>
				)}
			</div>
		</section>
	);
}
