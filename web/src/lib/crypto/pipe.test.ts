import { describe, expect, it } from 'vitest';
import { decryptWith, encryptToRecipient } from './age';
import {
	cancelPipe,
	createPipeReceiverKey,
	declinePipeConnection,
	decryptPipeFilename,
	encryptPipeFilename,
	formatPipeCode,
	initPipeRendezvous,
	joinPipe,
	leavePipe,
	normalizePipeCode,
	PipeRelayError,
	receivePipeStream,
	selectPipeConnection,
	sendPipeStream,
	streamToBlob,
	streamToBytes,
	streamToText,
	waitForPipeSelection,
	waitForPipeUpdate
} from './pipe';

describe('pipe code normalization and formatting', () => {
	it('normalizes valid 6-digit codes with spaces and hyphens', () => {
		expect(normalizePipeCode('123456')).toBe('123456');
		expect(normalizePipeCode(' 123456 ')).toBe('123456');
		expect(normalizePipeCode('123-456')).toBe('123456');
		expect(normalizePipeCode(' 123 - 456 ')).toBe('123456');
		expect(normalizePipeCode('987 654')).toBe('987654');
	});

	it('rejects invalid pipe codes', () => {
		for (const invalid of ['', '12345', '1234567', 'abcdef', '123-45a', '12 34 5', '   ']) {
			expect(() => normalizePipeCode(invalid)).toThrow('Code must be a 6-digit number');
		}
	});

	it('formats 6-digit codes with hyphen separator', () => {
		expect(formatPipeCode('123456')).toBe('123-456');
		expect(formatPipeCode('987-654')).toBe('987-654');
		expect(formatPipeCode(' 555 444 ')).toBe('555-444');
	});
});

describe('end-to-end pipe crypto', () => {
	const plaintextStream = (bytes: Uint8Array) =>
		new ReadableStream<Uint8Array>({
			start(controller) {
				// 16 KiB씩 넣어 age 64 KiB 청크 경계를 여러 번 넘게 한다
				const chunkSize = 16 * 1024;
				for (let offset = 0; offset < bytes.length; offset += chunkSize) {
					controller.enqueue(bytes.subarray(offset, Math.min(offset + chunkSize, bytes.length)));
				}
				controller.close();
			}
		});

	it('a stream encrypted to the receiver recipient opens only with that receiver identity', async () => {
		const receiver = await createPipeReceiverKey();
		const other = await createPipeReceiverKey();
		expect(receiver.recipient).toMatch(/^age1pq1[02-9ac-hj-np-z]+$/);
		expect(receiver.identity).not.toBe(other.identity);

		const payload = new Uint8Array(140 * 1024);
		for (let i = 0; i < payload.length; i++) {
			payload[i] = i % 251;
		}

		const ciphertext = await streamToBytes(
			await encryptToRecipient(receiver.recipient, plaintextStream(payload)),
			256 * 1024
		);

		expect(
			await streamToBytes(
				await decryptWith(receiver.identity, plaintextStream(ciphertext)),
				256 * 1024
			)
		).toEqual(payload);
		await expect(decryptWith(other.identity, ciphertext)).rejects.toThrow();
	});

	it('the encrypted filename header opens only with the receiver identity', async () => {
		const receiver = await createPipeReceiverKey();
		const other = await createPipeReceiverKey();

		const header = await encryptPipeFilename(receiver.recipient, 'report 2026 – 최종.pdf');

		expect(header).not.toContain('report');
		expect(await decryptPipeFilename(receiver.identity, header)).toBe('report 2026 – 최종.pdf');
		await expect(decryptPipeFilename(other.identity, header)).rejects.toThrow();
	});

	it('fails closed when ciphertext is corrupted', async () => {
		const receiver = await createPipeReceiverKey();
		const ciphertext = await encryptToRecipient(receiver.recipient, 'Untampered payload');
		ciphertext[ciphertext.length - 1] ^= 0xff;

		await expect(
			streamToText(await decryptWith(receiver.identity, plaintextStream(ciphertext)), 1024)
		).rejects.toThrow();
	});
});

describe('client API hooks', () => {
	const jsonResponse = (body: unknown, status = 200) =>
		new Response(JSON.stringify(body), {
			status,
			headers: { 'Content-Type': 'application/json' }
		});
	const errorResponse = (status: number, code: string) =>
		jsonResponse({ error: { code, message: 'server text' } }, status);

	it('initPipeRendezvous opens a session and maps the sender token', async () => {
		let sentBody = '';
		const mockFetchSuccess: typeof fetch = (_url, init) => {
			sentBody = String(init?.body ?? '');
			return Promise.resolve(
				jsonResponse(
					{
						code: '123456',
						expires_in: 180,
						sender_token: 'tok'
					},
					201
				)
			);
		};

		const res = await initPipeRendezvous('http://localhost:8080/', mockFetchSuccess);
		expect(JSON.parse(sentBody)).toEqual({});
		expect(res).toEqual({
			code: '123456',
			expiresIn: 180,
			senderToken: 'tok'
		});

		const mockFetch429: typeof fetch = async () => errorResponse(429, 'capacity_exceeded');
		await expect(initPipeRendezvous('http://localhost:8080', mockFetch429)).rejects.toThrow(
			'maximum capacity'
		);

		const mockFetch503: typeof fetch = async () => new Response('Disabled', { status: 503 });
		await expect(initPipeRendezvous('http://localhost:8080', mockFetch503)).rejects.toThrow(
			'not available'
		);
	});

	it('joinPipe sends only the recipient, returns this connection, and maps rejections', async () => {
		let observedCode = '';
		let observedBody = '';
		const mockFetch: typeof fetch = (_url, init) => {
			observedCode = (init?.headers as Record<string, string>)['X-Flick-Pipe-Code'];
			observedBody = String(init?.body ?? '');
			return Promise.resolve(
				jsonResponse(
					{
						connection_id: 'conn-1',
						verify_code: '042',
						device: 'Safari on iPhone',
						expires_in: 170
					},
					201
				)
			);
		};
		const joined = await joinPipe(
			'http://localhost:8080',
			'123-456',
			'age1pq1recipient',
			mockFetch
		);
		expect(observedCode).toBe('123456');
		expect(JSON.parse(observedBody)).toEqual({ recipient: 'age1pq1recipient' });
		expect(joined).toEqual({
			connectionId: 'conn-1',
			verifyCode: '042',
			device: 'Safari on iPhone',
			expiresIn: 170
		});

		for (const [status, code, message] of [
			[409, 'room_full', 'Too many devices are trying to connect. Ask the sender for a new code.'],
			[403, 'declined', 'The sender declined this device.'],
			[409, 'already_connected', 'Another device is already receiving this transfer.']
		] as const) {
			const rejection = joinPipe('http://localhost:8080', '123456', 'age1pq1recipient', () =>
				Promise.resolve(errorResponse(status, code))
			);
			await expect(rejection).rejects.toBeInstanceOf(PipeRelayError);
			await expect(rejection).rejects.toMatchObject({ reason: code, message });
		}

		await expect(
			joinPipe('http://localhost:8080', '123456', 'age1pq1recipient', () =>
				Promise.resolve(new Response('<html>', { status: 404 }))
			)
		).rejects.toMatchObject({ reason: 'not_found', message: 'Invalid or expired 6-digit code.' });
	});

	it('waitForPipeSelection re-polls /status until selected and rejects with the end reason', async () => {
		const answers = ['waiting', 'waiting', 'selected'];
		const seen: { url: string; headers: Record<string, string> }[] = [];
		const mockFetch: typeof fetch = (url, init) => {
			seen.push({ url: String(url), headers: init?.headers as Record<string, string> });
			return Promise.resolve(jsonResponse({ status: answers[seen.length - 1] }));
		};

		await waitForPipeSelection('http://localhost:8080/', '123-456', 'conn-1', mockFetch);

		expect(seen).toHaveLength(3);
		expect(seen[0]).toEqual({
			url: 'http://localhost:8080/api/pipe/status',
			headers: { 'X-Flick-Pipe-Code': '123456', 'X-Flick-Pipe-Connection': 'conn-1' }
		});

		for (const [status, code] of [
			[403, 'declined'],
			[410, 'not_selected']
		] as const) {
			await expect(
				waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', () =>
					Promise.resolve(errorResponse(status, code))
				)
			).rejects.toMatchObject({ reason: code });
		}
	});

	it('waitForPipeSelection retries one 5xx, then fails, and names a dropped connection', async () => {
		const sequence = (...responses: (() => Response)[]) => {
			let calls = 0;
			const fetcher: typeof fetch = () => Promise.resolve(responses[calls++]());
			return { fetcher, calls: () => calls };
		};
		const status = (value: string) => () => jsonResponse({ status: value });
		const proxyError = (code: number) => () => new Response('<html>', { status: code });

		const flaky = sequence(proxyError(524), status('waiting'), proxyError(502), status('selected'));
		await waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', flaky.fetcher);
		expect(flaky.calls()).toBe(4);

		const down = sequence(proxyError(502), proxyError(503));
		await expect(
			waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', down.fetcher)
		).rejects.toMatchObject({ status: 503 });
		expect(down.calls()).toBe(2);

		let dropped = 0;
		const socketDrop: typeof fetch = () => {
			dropped++;
			return dropped === 1
				? Promise.reject(new TypeError('Failed to fetch'))
				: Promise.resolve(jsonResponse({ status: 'selected' }));
		};
		await waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', socketDrop);
		expect(dropped).toBe(2);

		let aborted = 0;
		const abort: typeof fetch = () => {
			aborted++;
			return Promise.reject(new DOMException('aborted', 'AbortError'));
		};
		await expect(
			waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', abort)
		).rejects.toMatchObject({ name: 'AbortError' });
		expect(aborted).toBe(1);

		await expect(
			waitForPipeSelection('http://localhost:8080', '123456', 'conn-1', () =>
				Promise.resolve(errorResponse(404, 'not_found'))
			)
		).rejects.toMatchObject({
			reason: 'dropped',
			message: 'This device was disconnected while waiting. Enter the code again.'
		});
	});

	it('waitForPipeUpdate sends the sender token and since, and maps the waiting list', async () => {
		let observedUrl = '';
		let observedHeaders: Record<string, string> = {};
		const mockFetch: typeof fetch = (url, init) => {
			observedUrl = String(url);
			observedHeaders = init?.headers as Record<string, string>;
			return Promise.resolve(
				jsonResponse({
					status: 'waiting',
					version: 4,
					connections: [
						{
							connection_id: 'c1',
							index: 1,
							verify_code: '150',
							device: 'Chrome on Windows',
							recipient: 'age1pq1one',
							connected_seconds: 7
						}
					]
				})
			);
		};

		const update = await waitForPipeUpdate('http://localhost:8080', '123-456', 'tok', 3, mockFetch);
		expect(observedUrl).toBe('http://localhost:8080/api/pipe/wait?since=3');
		expect(observedHeaders['X-Flick-Pipe-Code']).toBe('123456');
		expect(observedHeaders['X-Flick-Pipe-Sender']).toBe('tok');
		expect(update).toEqual({
			status: 'waiting',
			version: 4,
			connections: [
				{
					connectionId: 'c1',
					index: 1,
					verifyCode: '150',
					device: 'Chrome on Windows',
					recipient: 'age1pq1one',
					connectedSeconds: 7
				}
			]
		});

		const ready = await waitForPipeUpdate('http://localhost:8080', '123456', 'tok', 4, () =>
			Promise.resolve(
				jsonResponse({ status: 'ready', version: 5, recipient: 'age1pq1first', connections: [] })
			)
		);
		expect(ready).toMatchObject({ status: 'ready', recipient: 'age1pq1first', connections: [] });

		await expect(
			waitForPipeUpdate('http://localhost:8080', '123456', 'tok', 0, () =>
				Promise.resolve(errorResponse(410, 'expired'))
			)
		).rejects.toThrow('This code expired.');
	});

	it('waitForPipeUpdate retries one 5xx or dropped socket, then fails', async () => {
		const waiting = () => jsonResponse({ status: 'waiting', version: 2, connections: [] });
		const sequence = (...steps: (() => Promise<Response>)[]) => {
			let calls = 0;
			const fetcher: typeof fetch = () => steps[calls++]();
			return { fetcher, calls: () => calls };
		};

		for (const failure of [
			() => Promise.resolve(new Response('<html>', { status: 502 })),
			() => Promise.reject(new TypeError('Failed to fetch'))
		]) {
			const flaky = sequence(failure, () => Promise.resolve(waiting()));
			await expect(
				waitForPipeUpdate('http://localhost:8080', '123456', 'tok', 1, flaky.fetcher)
			).resolves.toMatchObject({ status: 'waiting', version: 2 });
			expect(flaky.calls()).toBe(2);
		}

		const down = sequence(
			() => Promise.resolve(new Response('<html>', { status: 502 })),
			() => Promise.resolve(errorResponse(503, 'service_unavailable'))
		);
		await expect(
			waitForPipeUpdate('http://localhost:8080', '123456', 'tok', 1, down.fetcher)
		).rejects.toMatchObject({ status: 503, reason: 'service_unavailable' });
		expect(down.calls()).toBe(2);
	});

	it('select, decline, and cancel carry the sender token and connection', async () => {
		const calls: { url: string; headers: Record<string, string> }[] = [];
		const mockFetch: typeof fetch = (url, init) => {
			calls.push({ url: String(url), headers: init?.headers as Record<string, string> });
			return Promise.resolve(jsonResponse({ status: 'ok' }));
		};

		await selectPipeConnection('http://api', '123456', 'tok', 'c1', mockFetch);
		await declinePipeConnection('http://api', '123456', 'tok', 'c2', mockFetch);
		await cancelPipe('http://api', '123456', 'tok', mockFetch);

		expect(calls.map((call) => call.url)).toEqual([
			'http://api/api/pipe/select',
			'http://api/api/pipe/decline',
			'http://api/api/pipe/cancel'
		]);
		expect(calls.map((call) => call.headers['X-Flick-Pipe-Connection'])).toEqual([
			'c1',
			'c2',
			undefined
		]);
		expect(calls.every((call) => call.headers['X-Flick-Pipe-Sender'] === 'tok')).toBe(true);
	});

	it('leavePipe sends only the code and connection ID, kept alive past page unload', async () => {
		let captured: { url: string; init?: RequestInit } | undefined;
		const mockFetch: typeof fetch = (url, init) => {
			captured = { url: String(url), init };
			return Promise.resolve(jsonResponse({ status: 'left' }));
		};

		await leavePipe('http://api/', '123-456', 'c1', mockFetch);

		expect(captured?.url).toBe('http://api/api/pipe/leave');
		expect(captured?.init?.method).toBe('POST');
		expect(captured?.init?.keepalive).toBe(true);
		expect(captured?.init?.headers).toEqual({
			'X-Flick-Pipe-Code': '123456',
			'X-Flick-Pipe-Connection': 'c1'
		});
	});

	it('sendPipeStream passes headers, body, duplex and returns transferred bytes', async () => {
		let capturedMethod = '';
		let capturedHeaders: Record<string, string> = {};
		let capturedDuplex = '';
		let capturedBody: unknown = null;

		const mockFetch: typeof fetch = (_url, init) => {
			capturedMethod = init?.method ?? '';
			capturedHeaders = (init?.headers as Record<string, string>) ?? {};
			// @ts-expect-error test inspection
			capturedDuplex = init?.duplex ?? '';
			capturedBody = init?.body ?? null;
			return Promise.resolve(
				new Response(JSON.stringify({ status: 'completed', bytes_transferred: 1024 }), {
					status: 200
				})
			);
		};

		// A request body stream can be consumed only once, so each call gets a fresh one.
		const makeStream = () =>
			new ReadableStream<Uint8Array>({
				start(c) {
					c.close();
				}
			});

		const bytes = await sendPipeStream({
			baseUrl: 'http://localhost:8080',
			code: '987-654',
			senderToken: 'tok',
			stream: makeStream(),
			kind: 'file',
			encryptedFilename: 'enc_filename_token',
			fetcher: mockFetch
		});

		expect(bytes).toBe(1024);
		expect(capturedMethod).toBe('POST');
		expect(capturedHeaders['X-Flick-Pipe-Code']).toBe('987654');
		expect(capturedHeaders['X-Flick-Pipe-Sender']).toBe('tok');
		expect(capturedHeaders['Flick-Kind']).toBe('file');
		expect(capturedHeaders['Flick-Encrypted-Filename']).toBe('enc_filename_token');
		// Plaintext HTTP/1.1 targets get a buffered Blob: Chromium streams uploads only over HTTP/2.
		expect(capturedDuplex).toBe('');
		expect(capturedBody).toBeInstanceOf(Blob);

		await sendPipeStream({
			baseUrl: 'https://flick.example',
			code: '987-654',
			senderToken: 'tok',
			stream: makeStream(),
			fetcher: mockFetch
		});
		expect(capturedDuplex).toBe('half');

		const mockFetch502: typeof fetch = () =>
			Promise.resolve(new Response('Disconnected', { status: 502 }));
		await expect(
			sendPipeStream({
				baseUrl: 'http://localhost:8080',
				code: '987654',
				senderToken: 'tok',
				stream: makeStream(),
				fetcher: mockFetch502
			})
		).rejects.toThrow('Receiver disconnected during live transfer.');
	});

	it('receivePipeStream retrieves headers and response stream', async () => {
		const testBytes = new TextEncoder().encode('streamed stream');
		let observedConnection = '';
		const mockFetch: typeof fetch = (_url, init) => {
			observedConnection = (init?.headers as Record<string, string>)['X-Flick-Pipe-Connection'];
			return Promise.resolve(
				new Response(
					new ReadableStream({
						start(controller) {
							controller.enqueue(testBytes);
							controller.close();
						}
					}),
					{
						status: 200,
						headers: {
							'Flick-Kind': 'text',
							'Flick-Encrypted-Filename': 'none'
						}
					}
				)
			);
		};

		const res = await receivePipeStream('http://localhost:8080', '123-456', 'conn-1', mockFetch);
		expect(observedConnection).toBe('conn-1');
		expect(res.kind).toBe('text');
		expect(res.encryptedFilename).toBe('none');

		const receivedText = await streamToText(res.stream, 1024);
		expect(receivedText).toBe('streamed stream');

		await expect(
			receivePipeStream('http://localhost:8080', '123456', 'conn-1', () =>
				Promise.resolve(errorResponse(410, 'not_selected'))
			)
		).rejects.toMatchObject({
			reason: 'not_selected',
			message: 'The sender chose another device.'
		});
	});

	it('sendPipeStream streams relative baseUrl over https origins and buffers over http', async () => {
		const originalWindow = globalThis.window;
		try {
			const makeStream = () =>
				new ReadableStream<Uint8Array>({
					start(controller) {
						controller.enqueue(new Uint8Array([1, 2, 3]));
						controller.close();
					}
				});

			Object.defineProperty(globalThis, 'window', {
				configurable: true,
				value: { location: { href: 'https://flick.example.com/' } }
			});
			let httpsInit: RequestInit | undefined;
			await sendPipeStream({
				baseUrl: '/',
				code: '123456',
				senderToken: 'tok',
				stream: makeStream(),
				fetcher: (_url, init) => {
					httpsInit = init;
					return Promise.resolve(
						new Response(JSON.stringify({ status: 'completed', bytes_transferred: 3 }), {
							status: 200
						})
					);
				}
			});
			expect(httpsInit?.body).toBeInstanceOf(ReadableStream);
			expect((httpsInit as RequestInit & { duplex?: string })?.duplex).toBe('half');

			Object.defineProperty(globalThis, 'window', {
				configurable: true,
				value: { location: { href: 'http://localhost:5173/' } }
			});
			let httpInit: RequestInit | undefined;
			await sendPipeStream({
				baseUrl: '/',
				code: '123456',
				senderToken: 'tok',
				stream: makeStream(),
				fetcher: (_url, init) => {
					httpInit = init;
					return Promise.resolve(
						new Response(JSON.stringify({ status: 'completed', bytes_transferred: 3 }), {
							status: 200
						})
					);
				}
			});
			expect(httpInit?.body).toBeInstanceOf(Blob);
			expect((httpInit as RequestInit & { duplex?: string })?.duplex).toBeUndefined();
		} finally {
			Object.defineProperty(globalThis, 'window', {
				configurable: true,
				value: originalWindow
			});
		}
	});

	it('streamToBlob and streamToBytes cancel and throw when maxBytes is exceeded', async () => {
		let cancelled = false;
		const makeOversized = () =>
			new ReadableStream<Uint8Array>({
				pull(controller) {
					controller.enqueue(new Uint8Array(64));
				},
				cancel() {
					cancelled = true;
				}
			});

		await expect(streamToBlob(makeOversized(), 100)).rejects.toMatchObject({
			name: 'PipeRelayError',
			reason: 'payload_too_large',
			status: 413
		});
		expect(cancelled).toBe(true);

		const small = new ReadableStream<Uint8Array>({
			start(controller) {
				controller.enqueue(new Uint8Array([10, 20]));
				controller.enqueue(new Uint8Array([30]));
				controller.close();
			}
		});
		const { blob, size } = await streamToBlob(small, 10);
		expect(size).toBe(3);
		expect(new Uint8Array(await blob.arrayBuffer())).toEqual(new Uint8Array([10, 20, 30]));
	});
});
