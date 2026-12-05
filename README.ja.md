# Flick

[English](README.md) | [한국어](README.ko.md) | **日本語**

Flickは、機密情報やファイルを1回限りのリンクで共有するセルフホスト型オープンソースサービスです。アップロード前にブラウザまたはCLIで内容を暗号化し、1度開かれるか有効期限を過ぎるとサーバーから削除します。

**ライブデモ：** https://flick.makana.cc/ · **利用・開発ガイド：** https://flick.makana.cc/guides/

## 主な機能

- **1回限りの暗号化リンク：** メモ、ファイル（複数ファイルやフォルダーは1つのアーカイブに圧縮）、構造化テンプレート（ログイン、カード、個人情報、カスタム）を、5分から7日の有効期限で共有できます。
- **任意のパスワード保護：** パスワードを設定しない場合、復号鍵はURLフラグメント（`#key=...`）にのみ含まれ、サーバーへは送信されません。パスワードを設定した場合はリンクとパスワードの両方が必要になり、5回誤るとサーバーから削除されます。
- **リアルタイム転送：** 6桁のコードと3桁の確認番号を使い、開いている2台の端末間でテキストやファイルを直接送信できます。暗号文はAPIのメモリ上をストリーム通過するだけで、データベースやオブジェクトストレージには書き込まれません。
- **秘密のリクエスト：** 相手に渡す提出用リンクと自分専用の受取用リンクを発行し、相手から最初に提出された内容だけを1回開けます。詳細な仕様は[リクエストリンク仕様](docs/architecture/request-links.md)を参照してください。
- **アカウント不要の管理リンク：** ログインなしで未開封の確認や送信の取り消しができます。管理リンクは配信の期限とともに失効し、内容の復号や紛失した受取人用リンクの復元には使えません。Flickは送信履歴を保持しないため、必要なリンクは各自で保存してください。
- **柔軟なストレージと非同期削除：** 小さな暗号化データはPostgreSQL内に直接保存し、大きなファイルはS3互換オブジェクトストレージへ保存します（OCIとCloudflare R2など複数の名前付きバックエンドをバックエンドごとの容量上限付きで併用可能）。開封済み・期限切れのデータは非同期ワーカーが削除します。
- **多言語Web UI：** 英語・韓国語・日本語に対応しています。

## セキュリティモデル

```text
The server should never know the plaintext secret, passphrase, or derived key.
```

- **端末内での暗号化：** ブラウザとCLIは送信ごとに`ML-KEM-768`と`X25519`を組み合わせた耐量子ハイブリッド鍵を新規生成し、[age](https://age-encryption.org/)形式で暗号化します。大きなファイルは64 KiB単位のチャンクで暗号化し、最終チャンクの検証が完了するまで内容を表示しません。
- **鍵の扱い：** パスワードなしの場合、鍵はURLフラグメント（`#key=AGE-SECRET-KEY-PQ-1…`）のみで受け渡されるため、HTTPリクエストやアクセスログに残りません。パスワードありの場合は、ageの`scrypt`モード（work factor 18）で鍵をラップし、別途導出したアクセス証明（`PBKDF2-SHA-256`、600,000回反復）のハッシュだけをサーバーに保存します。内蔵ジェネレーターは80ビットのパスワードを生成します。
- **リアルタイム転送：** 受信側のブラウザが一時的な鍵ペアを生成して公開鍵だけを送り、送信側がその公開鍵で暗号化します。サーバーは暗号文をメモリ上で中継するだけです。
- **Web暗号化の限界：** ブラウザ利用時は、サーバーが配信するJavaScriptを信頼する必要があります。この方式はデータベース・ログ・バックアップの流出は防ぎますが、悪意のある運営者からは保護できません。`SHA256SUMS`で検証したコマンドラインクライアントを使えば、配信コードへの信頼を排除できます。

Flickは一時的な受け渡し用ツールであり、パスワードマネージャーや長期保管庫ではありません。脅威モデルとフォーマットの詳細は[security-model.md](docs/architecture/security-model.md)と[age-format-v1.md](contracts/age-format-v1.md)を参照してください。

## コマンドラインクライアント（`flick`）

`flick`は、ブラウザと同じローカル暗号化方式でターミナルから送信・開封を行えるCLIツールです。

### インストール

macOS・Linux・Windows向けのビルド済みバイナリが、各`cli/v*`[リリース](https://github.com/Felix-LeeSM/flick-drop/releases)に`SHA256SUMS`とともに公開されています。実行前に必ずチェックサムを検証してください。

**macOS / Linux：**

```bash
version=v0.4.0
platform=darwin_arm64   # または darwin_amd64, linux_amd64, linux_arm64
base=https://github.com/Felix-LeeSM/flick-drop/releases/download/cli/$version

curl -fsSLO "$base/flick_${version}_${platform}.tar.gz"
curl -fsSLO "$base/SHA256SUMS"
shasum -a 256 --ignore-missing -c SHA256SUMS   # Linuxでは sha256sum -c

tar -xzf "flick_${version}_${platform}.tar.gz"
sudo install -m 0755 flick /usr/local/bin/flick
flick version
```

**Windows：** 同じリリースから`flick_<version>_windows_amd64.tar.gz`と`SHA256SUMS`をダウンロードし、`Get-FileHash flick_<version>_windows_amd64.tar.gz -Algorithm SHA256`で検証したうえで、`flick.exe`を`PATH`の通ったディレクトリへ配置してください。

**ソースからビルド（Go 1.26以降）：**

```bash
go install github.com/Felix-LeeSM/flick-drop/cmd/flick@latest
```

> `cli/v*`タグはGoモジュールバージョンではないため、バージョンを固定したい場合はリリースページに記載されたコミットハッシュを指定してください。

### 使い方

```bash
# 接続先のFlickインスタンスを指定（以下はデモ環境。セルフホスト時は自分のオリジンに変更）
export FLICK_SERVER=flick.makana.cc   # スキーム省略時は https:// で接続

# パスワードなしで送信（鍵は #key=... に含まれる）
flick send "sk-live-example"
kubectl get secret db -o jsonpath='{.data.password}' | base64 -d | flick send
printf '%s' "$TOKEN" | flick send   # パイプ入力はバイト単位でそのまま送信（echoは末尾に改行を付与）

# パスワード保護やファイル送信
flick send -passphrase -ttl 24h "the database password"
flick send -generate-passphrase "the database password"   # 80ビットのパスワードを生成してstderrに表示します
flick send -file ./credentials.json -ttl 30m

# 構造化クレデンシャル（Webのログイン・カード・本人確認・カスタムフォーム）をJSONで送信
flick send -credential login.json

# 対話形式で入力して送信
flick send

# 開封と消費: ペイロードは0600ファイルに保存され、パスのみ出力される
flick open 'https://flick.makana.cc/s/abc123#key=...'
# ペイロード本体を標準出力へ出す場合（テキストはバイトそのまま、クレデンシャルは label: value 形式）
flick open -reveal https://flick.makana.cc/s/abc123 > recovered.txt

# 相手に1回限りの秘密を依頼: 共有用の提出リンクと個人保管用の受取リンクを出力
# （復号鍵は受取リンクにのみ含まれる）
flick request -ttl 24h -note "ステージングのパスワードをお願いします"
flick submit 'https://flick.makana.cc/r/abc#submit=...&fp=...' "here it is"
flick receive - < retrieval-link.txt

# 近くの端末へリアルタイム転送: サーバーには保存せず、受信者が読み上げる3桁の番号で確認
# （エージェント向け: -confirm auto または -confirm <nnn>）
flick send -live "wifi password"
# 受信者は表示された https://.../#code=305817 をブラウザで開くか、ターミナルで実行
flick open 'https://flick.makana.cc/#code=305817'   # または flick open 305817
```

フラグは位置引数の前後どちらにも置けます。コマンド引数は`ps`やシェル履歴に残るため、パスワードはフラグで受け付けません。スクリプトから利用する場合は、プロンプトの代わりに環境変数`FLICK_PASSPHRASE`を設定してください。

`-reveal`を指定しない限り、復号された値が標準出力に出ることはないため、ターミナルのスクロールバックやエージェント・CIログに機密情報が残りません。既定では`0600`のファイルに保存してパスだけを出力し、`flick open -json`も`-reveal`を併用しない限りシークレットフィールドの値を除いた構造のみを出力します。

## セルフホスト

Flickはマネージドデータベースを使わず、小規模なKubernetesクラスターやOCI Always Freeリソースで運用できるよう設計されています。OCIのクォータやAlways Freeの条件は変更される場合があるため、自身のテナンシーで最新の上限を確認してください。

- **必須構成：** `flick-web`（ビルド済みSvelteKitアプリを配信するnginx）、`flick-api`（Go HTTP API）、`flick-worker`（Goクリーンアップワーカー）、`nats`（NATS JetStream）、PostgreSQL 17（`flick_api`・`flick_worker`データベース）。
- **任意構成：** Valkey（リアルタイム転送に必須）、S3互換オブジェクトストレージ（未使用時のファイルサイズ上限はDBインライン上限の1 MiB）。
- **コンテナイメージ：** `docker.io/haradwaith/flick-api`、`flick-worker`、`flick-web`として公開しており、バージョンまたはコミットのタグを付与しています（`latest`タグはありません）。
- **HTTPS必須：** Flickは必ずHTTPSで公開してください。`localhost`以外から`http://`でアクセスすると、Webアプリはすべての画面の代わりに「https://で開いてください。」の案内を表示し、`flick` CLIはそのサーバーとリンクを拒否します。
- **マニフェストと設定：** Kubernetesマニフェストは[`deploy/base`](deploy/base)にあります。[k3s手順書](docs/runbook/k3s-base.md)や[OCI Always Free手順書](docs/runbook/oci-free-tier.md)を参照し、環境変数は[`.env.example`](.env.example)と[env-contract.md](docs/architecture/env-contract.md)で確認してください。

## リポジトリの範囲

このリポジトリは公開リポジトリです。ソースコード、Dockerfile、汎用のKubernetesマニフェスト、環境変数のサンプル、ドキュメントのみを含みます。認証情報、kubeconfig、秘密鍵、管理者トークン、本番ドメイン（上記のデモを除く）、実際のバケット名、データベース・PVC・バックアップのダンプは、非公開の運用リポジトリまたはローカルオーバーレイに置いてください。

## ローカル開発

ツールバージョンは`mise`で固定しています。

```sh
mise install
mise trust
direnv allow
```

`.env.example`をコピーして`.env.local`を作成し（`.envrc`が自動で読み込みます。実際の認証情報はコミットしないでください）、開発スタックを起動します。

```sh
mise run dev
```

主なチェックコマンド：

```sh
mise run check       # ローカルCIのエントリポイント
mise run smoke-nats  # NATSスモークテスト
mise run images      # ローカルコンテナイメージのビルド
mise run manifests   # Kubernetesマニフェストの検証
mise run smoke-k3d   # ローカルk3dデプロイのスモークテスト（任意）
```

> Docker・k3d・kubectl・Nodeなどのローカルツールが未導入の項目は、失敗せず`skipped`と出力されます。全項目通過とみなす前に出力を確認してください。

## ドキュメント（英語）

**アーキテクチャ**
- [Service topology](docs/architecture/service-topology.md) · [Security model](docs/architecture/security-model.md) · [Storage model](docs/architecture/storage-model.md) · [Database schema](docs/architecture/database-schema.md)
- [Event contract](docs/architecture/event-contract.md) · [Request-link contract](docs/architecture/request-links.md) · [Environment contract](docs/architecture/env-contract.md)
- [Deployment target](docs/architecture/deployment-target.md) · [Implementation choices](docs/architecture/implementation-choices.md) · [CI and testing](docs/architecture/ci-testing.md) · [Agent workflow](docs/architecture/agent-workflow.md)

**運用手順書・ロードマップ**
- [Local development](docs/runbook/local-dev.md) · [Container images](docs/runbook/container-images.md) · [k3s base manifests](docs/runbook/k3s-base.md) · [k3d smoke](docs/runbook/k3d-smoke.md) · [OCI Free Tier deployment](docs/runbook/oci-free-tier.md) · [Roadmap](docs/ROADMAP.md)

## ライセンス

Flickは[Apache License 2.0](LICENSE)のもとで公開されています。
