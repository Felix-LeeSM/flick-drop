<script lang="ts">
import './layout.css';
import favicon from '#lib/assets/favicon.svg';
import InsecureOriginPage from '#lib/components/InsecureOriginPage.svelte';
import { initializeLocale } from '#lib/i18n/locale.svelte.js';
import { initializeTheme } from '#lib/state/theme.js';
import { browser } from '$app/env';

let { children } = $props();

initializeTheme();
// Before any page mounts: a child's onMount runs before this layout's and would capture English.
initializeLocale();
// age's hybrid recipients run in pure JS without crypto.subtle, so the browser alone does not stop crypto on an http:// page the network can rewrite.
const insecure = browser && !window.isSecureContext;
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
	<meta name="color-scheme" content="light dark" />
	<script>
		(() => {
			try {
				const stored = window.localStorage.getItem('flick-theme');
				const prefersDark = window.matchMedia('(prefers-color-scheme: dark)').matches;
				const isDark = stored === 'dark' || (stored !== 'light' && prefersDark);
				document.documentElement.classList.toggle('dark', isDark);
				document.documentElement.dataset.theme = isDark ? 'dark' : 'light';
				document.documentElement.style.colorScheme = isDark ? 'dark' : 'light';
			} catch {
				// Keep the server-rendered light theme if storage or media queries are unavailable.
			}
		})();
	</script>
</svelte:head>

{#if insecure}
	<InsecureOriginPage />
{:else}
	{@render children()}
{/if}
