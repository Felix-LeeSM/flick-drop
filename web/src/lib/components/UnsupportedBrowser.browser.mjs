import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';
import { chromium } from 'playwright';

const baseUrl = process.env.FLICK_WEB_URL ?? 'http://127.0.0.1:5173';
const notice = /This browser is too old for Flick/;
let browser;
before(async () => {
	browser = await chromium.launch();
});
after(async () => {
	await browser?.close();
});

// app.html의 인라인 검사는 Tailwind 4가 기대는 @property(CSSPropertyRule)와 color-mix 둘 다 본다.
const missingFeatures = {
	'CSS @property': () => {
		delete window.CSSPropertyRule;
	},
	'color-mix()': () => {
		const supports = CSS.supports.bind(CSS);
		CSS.supports = (...args) => !String(args.join(' ')).includes('color-mix') && supports(...args);
	}
};
for (const [feature, remove] of Object.entries(missingFeatures)) {
	test(`a browser without ${feature} is told to update before opening anything`, async () => {
		const page = await browser.newPage();
		try {
			await page.addInitScript(remove);
			await page.goto(`${baseUrl}/s/anything`);
			await page.getByRole('alert').filter({ hasText: notice }).waitFor();
		} finally {
			await page.close();
		}
	});
}

test('a current browser sees no unsupported-browser notice', async () => {
	const page = await browser.newPage();
	try {
		await page.goto(`${baseUrl}/`);
		await page.locator('#svelte-announcer').waitFor({ state: 'attached' });
		assert.equal(await page.getByText(notice).count(), 0);
	} finally {
		await page.close();
	}
});

// A non-loopback http:// page has no secure context; age's hybrid recipients still run in pure JS there, so the app must refuse.
for (const [path, hash] of [
	['/', '#key=fragment'],
	['/s/anything', '#key=fragment'],
	['/', '#code=123456']
]) {
	test(`an http:// page outside localhost (${path}${hash}) creates and opens nothing and points to https://`, async () => {
		const page = await browser.newPage({ viewport: { width: 320, height: 640 } });
		const apiCalls = [];
		try {
			await page.addInitScript(() => {
				Object.defineProperty(window, 'isSecureContext', { value: false });
				Object.defineProperty(Crypto.prototype, 'subtle', { get: () => undefined });
				document.documentElement.style.fontSize = '150%';
			});
			page.on('request', (request) => {
				if (new URL(request.url()).pathname.startsWith('/api/')) {
					apiCalls.push(request.url());
				}
			});
			await page.goto(`${baseUrl}${path}?q=1${hash}`);
			const notice = page.getByRole('alert').filter({ hasText: 'Open this over https://.' });
			await notice.waitFor();
			const link = notice.getByRole('link', { name: 'Try the https:// address' });
			assert.equal(
				await link.getAttribute('href'),
				`https://${new URL(baseUrl).host}${path}?q=1${hash}`
			);
			assert.equal(await page.title(), 'Needs a secure address - Flick');
			assert.equal(await page.getByRole('dialog').count(), 0);
			assert.equal(await page.getByLabel('Message', { exact: true }).count(), 0);
			assert.equal(await page.getByRole('button', { name: 'Open', exact: true }).count(), 0);
			assert.deepEqual(apiCalls, []);
			assert.ok(
				await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)
			);
		} finally {
			await page.close();
		}
	});
}
