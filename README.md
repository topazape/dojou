# dojou

dojou は macOS 上で動く Mozc の IPC プロキシです。Unix ドメインソケットで gRPC リクエストを受信し、Mach IPC で Mozc Server に転送して、その応答を返します。

## 動作環境

Apple Silicon Mac が必要です。[mozc-server-macos の手順](https://github.com/topazape/mozc-server-macos) に従って、Mozc の LaunchAgent を登録してください。Mozc と dojou は同じログインユーザーで起動します。

## Homebrew でインストールして起動する

```sh
brew install --HEAD topazape/tap/dojou
brew services start dojou
```

再起動するには `brew services restart dojou`、停止するには `brew services stop dojou` を実行します。

## ソースからビルドして起動する

Go 1.27.5 以降を用意してください。リポジトリのルートで次を実行すると、dojou がフォアグラウンドで起動します。

```sh
CGO_ENABLED=0 go build -o /tmp/dojou ./cmd/dojou
/tmp/dojou serve
```

## クライアントからの接続

接続先は `unix:///tmp/dojou-<UID>/mozc.sock` です。`<UID>` は `id -u` で確認できます。ディレクトリの権限は `0700`、ソケットは `0600` です。

[API 定義](api/mozc.proto) の `/dojou.mozc.v1.Mozc/Call` に、シリアライズした Mozc の `commands.Input` を `google.protobuf.BytesValue.value` に入れて送信します。応答の `value` に入るのは、Mozc の `commands.Output` のバイト列です。Mozc のエラーコードは `Output` に含まれ、Mach IPC の通信エラーは gRPC ステータスで返ります。ペイロードの上限は送受信ともに 16 MiB です。

クライアントは `CREATE_SESSION` で取得した ID を後続の操作に渡し、使い終えたら `DELETE_SESSION` を送信します。タイムアウトまでに応答が届かなくても、Mozc が操作を処理している場合があります。dojou はリクエストを自動で再送せず、入力や変換結果をログに出力しません。

## テスト

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 DOJOU_TEST_MOZC=1 go test -count=1 ./...
```

最初のコマンドは Mach メッセージの配置、バイト列の中継、ソケットの権限、二重起動の防止、異常終了後の再起動を検証します。次のコマンドでは登録済みの Mozc LaunchAgent を使い、gRPC 経由で二つのセッションを作って別々の入力を変換します。
