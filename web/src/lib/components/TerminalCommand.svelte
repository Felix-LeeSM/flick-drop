<script lang="ts">
import { ChevronDownIcon, TerminalIcon } from '@lucide/svelte';
import UrlField from '#lib/components/UrlField.svelte';
import { t } from '#lib/i18n/index.js';
import { resolve } from '$app/paths';

type Props = {
	summary: string;
	command: string;
	id: string;
	note?: string;
	oncopied?: () => void;
};

let { summary, command, id, note, oncopied }: Props = $props();
</script>

<details class="group grid min-w-0 gap-2">
	<summary
		class="mx-auto flex min-h-11 w-fit max-w-full cursor-pointer list-none items-center justify-center gap-1.5 rounded-md px-3 text-xs font-medium text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden"
	>
		<TerminalIcon class="size-4 shrink-0" aria-hidden="true" />
		{summary}
		<ChevronDownIcon
			class="size-4 shrink-0 transition-transform group-open:rotate-180 motion-reduce:transition-none"
			aria-hidden="true"
		/>
	</summary>
	<div class="grid min-w-0 gap-1.5 rounded-xl border border-border bg-muted/20 p-3.5 text-left">
		<UrlField
			value={command}
			{id}
			wrap
			copyLabel={t().common.terminal.copyCommand}
			{oncopied}
		/>
		<p class="text-xs text-muted-foreground">
			{t().common.terminal.needsCli} ·
			<a class="font-medium text-foreground underline underline-offset-4" href={`${resolve('/guides')}#source`}>{t().common.terminal.installGuide}</a>
		</p>
		{#if note}<p class="text-xs text-muted-foreground">{note}</p>{/if}
	</div>
</details>
