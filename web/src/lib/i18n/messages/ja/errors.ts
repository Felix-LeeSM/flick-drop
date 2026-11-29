import type { errors as source } from '../en/errors';

export const errors: typeof source = {
	invalidPassphrase: 'パスワードが正しくありません。',
	noLongerAvailable: 'この内容はもう開けません。',
	fileTooLarge: 'ファイルが大きすぎます。',
	storageFull: 'Flickの保存容量がいっぱいです。しばらくしてからもう一度お試しください。',
	uploadFailed: 'アップロードに失敗しました。もう一度お試しください。',
	notReady: 'Flickの準備ができていません。少し待ってからもう一度お試しください。',
	serverFailed: 'Flickが処理を完了できませんでした。もう一度お試しください。',
	requestFailed: '処理を完了できませんでした。入力内容を確認して、もう一度お試しください。',
	rateLimited: '短時間に操作が多すぎます。少し待ってからもう一度お試しください。',
	largeUploadStartFailed: 'ファイルのアップロードを開始できませんでした。もう一度お試しください。',
	uploadSizeMismatch: 'ファイルを最後までアップロードできませんでした。もう一度お試しください。',
	uploadCancelled: 'アップロードをキャンセルしました。',
	uploadUnreachable:
		'ファイルのアップロード先に接続できませんでした。接続を確認して、もう一度お試しください。',
	uploadStartFailed: 'アップロードを開始できませんでした。もう一度お試しください。',
	flickUnreachable: 'Flickに接続できませんでした。接続を確認して、もう一度お試しください。',
	unreadableSecret: '受け取った内容を読み取れませんでした。',
	managementUnavailable: '管理リンクは利用できません。',
	deliveryStatusUnverified: 'リンクの状態を確認できませんでした。もう一度お試しください。',
	deliveryStatusUnreachable:
		'リンクの状態を更新できませんでした。接続を確認して、もう一度お試しください。',
	notCancellable: 'このリンクはもうキャンセルできません。',
	tooManyStatusChecks: '状態を確認する回数が多すぎます。少し待ってからもう一度お試しください。',
	page: {
		notFoundTitle: 'ページが見つかりません',
		errorTitle: (status: number) => `エラー ${status}`,
		label: (status: number) => `エラー ${status}`,
		notFoundHeading: 'ここには何もありません。',
		failedHeading: '問題が発生しました。',
		notFoundBody:
			'このアドレスにページはありません。リンクに入力ミスがないか確認するか、トップに戻って新しく始めてください。',
		failedBody:
			'予期しないエラーでページが中断されました。たいていはトップページからやり直せば解決します。',
		cta: 'リンクを作成'
	},
	insecure: {
		title: '安全なアドレスが必要です',
		label: 'httpsではありません',
		heading: 'https://で開いてください。',
		body: 'このページは暗号化されていないhttp://で届いたため、同じネットワークの誰かが途中で書き換えられます。そのため、ここでは何も作成したり開いたりしません。',
		operator:
			'このサーバーを運用している場合は、HTTPSを設定してください。http://はこのコンピューター（localhost）でのみ使えます。',
		cta: 'https://のアドレスで開く'
	}
};
