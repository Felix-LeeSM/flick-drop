<script lang="ts">
import { LockOpenIcon } from '@lucide/svelte';
import { buttonVariants } from '#lib/components/ui/button/index.js';
import { t } from '#lib/i18n/index.js';
import { cn } from '#lib/utils.js';

const httpsUrl = `https://${location.host}${location.pathname}${location.search}${location.hash}`;
</script>

<svelte:head>
	<title>{t().errors.insecure.title} - Flick</title>
	<meta name="robots" content="noindex, nofollow" />
</svelte:head>

<!-- No SiteHeader: its #code= handling would start a live receive behind this page. -->
<main class="min-h-screen px-3 py-4 text-foreground sm:px-5 sm:py-6">
	<section
		role="alert"
		class="mx-auto grid min-h-[calc(100dvh-2rem)] w-full max-w-xl grid-cols-[minmax(0,1fr)] content-center place-items-center gap-4 py-16 text-center sm:min-h-[calc(100dvh-3rem)] sm:py-24"
	>
		<p class="micro flex items-center gap-1.5 text-muted-foreground">
			<LockOpenIcon class="size-3.5 text-primary" aria-hidden="true" />
			{t().errors.insecure.label}
		</p>
		<h1 class="font-serif text-5xl leading-[1.06] sm:text-6xl">{t().errors.insecure.heading}</h1>
		<p class="max-w-sm text-sm leading-relaxed text-muted-foreground">{t().errors.insecure.body}</p>
		<p class="max-w-sm text-sm leading-relaxed text-muted-foreground">{t().errors.insecure.operator}</p>
		<a href={httpsUrl} class={cn(buttonVariants({ variant: 'default' }), 'mt-2 h-auto min-h-11 whitespace-normal px-5')}>
			{t().errors.insecure.cta}
		</a>
	</section>
</main>
