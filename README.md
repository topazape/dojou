# dojou

dojou は macOS 上で動く日本語入力用の変換サービスです。Unix ドメインソケットで gRPC リクエストを受信し、起動設定で選んだ Mozc または Karukan に入力を渡します。

## 動作環境

Apple Silicon Mac が必要です。dojou 単体をインストールできます。既定の Mozc エンジンで変換する場合は、[mozc-server-macos の手順](https://github.com/dojou-dev/mozc-server-macos) に従って、Mozc の LaunchAgent を登録してください。Mozc と dojou は同じログインユーザーで起動します。

## Homebrew でインストールして起動する

```sh
brew install --HEAD dojou-dev/tap/dojou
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

接続先は `unix:///tmp/dojou-<UID>/dojou.sock` です。`<UID>` は `id -u` で確認できます。ディレクトリの権限は `0700`、ソケットは `0600` です。

通常の入力には [Common Conversion API](api/conversion.proto) の `dojou.ime.v1.InputMethod` を使います。`Open` で入力コンテキストを取得し、`Apply` で打鍵・確定・リセットを送信し、`Close` で閉じます。有効なコンテキストは一つです。確定文字列は応答順に一度だけ挿入してから表示を更新します。

設定画面は [管理 API](api/settings.proto) の `Get` で、使用中のエンジンが対応する設定値と履歴消去の可否を取得します。`Update` は指定した設定のみを更新し、`ClearHistory` は変換・予測の学習履歴を消去します。どちらも入力コンテキストは不要です。

## 変換設定

`dojou serve` は起動時に `$XDG_CONFIG_HOME/dojou/config.toml` を読み込みます。デーモンの起動環境で `XDG_CONFIG_HOME` が未設定または相対パスの場合、macOS の既定は `~/Library/Application Support/dojou/config.toml` です。ファイルがなければ、親ディレクトリと次の既定設定を作成します。

```toml
engine = "mozc"

[engines.mozc]
live_conversion = false
```

Mozc で入力中に変換結果を表示するには `live_conversion = true` に変更し、dojou を再起動します。Homebrew 版では `brew services restart dojou` を使います。起動時に既存の設定を読み込み、省略した項目には既定値を使います。

Yanagi v0.4.1 以前は旧ソケットを使います。更新時は `dojou.sock` に対応する Yanagi と dojou を組み合わせ、dojou を再起動して Yanagi を起動し直してください。対応する Yanagi が未配布の場合は、そのソースからビルドできます。

## エンジンを確認・切り替える

```sh
dojou engine list
dojou engine info
dojou engine doctor karukan
dojou engine use karukan
brew services restart dojou
```

- `dojou engine` と `dojou engine list` は全対応エンジンを表示します。`*` は稼働中の dojou が使うエンジンです。設定と異なる場合は `Next start` に次回の選択が出ます。一覧には直近の応答状態を表示し、起動後に応答を確認していない場合は `installed` と表示します。
- `info [engine]` は実行ファイルや設定、Mozc の LaunchAgent と Mach IPC、稼働中の Karukan の PID とモデル名を表示します。
- `doctor [engine]` は検査結果と対処方法を表示します。`FAIL` があれば終了コードは 1 です。`WARN` は注意点、`SKIP` は未検証項目です。Mozc の疎通確認で登録済みの LaunchAgent が起動する場合があります。未起動の Karukan ではファイルと設定を確認し、モデルの取得やロードは行いません。入力コンテキストが開いている間は打鍵を優先し、Karukan の `info` と `doctor` は前回の応答を使用します。最新のモデル名や疎通を確認するには、Yanagi から別の入力ソースに切り替えてから再度実行してください。
- `info` と `doctor` の対象を省略すると使用中のエンジンを、停止中は起動設定のエンジンを調べます。
- `use <engine>` は実行ファイルを確認し、設定ファイルの `engine` を更新します。既存のコメントと他の設定を保持します。デーモンに接続できる場合はデーモンが返す設定パス、それ以外は CLI の環境で決まるパスを使います。表示された Homebrew コマンドで起動または再起動してください。

`ready` は入力を受け付けるエンジンの応答を確認できた状態です。Karukan のモデルのロード状況は `info` で個別に確認してください。`installed` は実行ファイルを検出し、応答は未確認の状態です。`not installed` は実行ファイル未検出、`error` は検査で問題を検出した状態です。Mozc は Apple Silicon の Homebrew 標準パス、Karukan は PATH と `/opt/homebrew/bin` を確認します。

### Karukan で入力する

1. `brew install dojou-dev/tap/karukan-server-macos` で変換サーバーを用意します。辞書とモデルの準備は [Karukan のセットアップ](https://github.com/dojou-dev/karukan-server-macos#辞書と変換モデル) を参照してください。
2. `dojou engine use karukan` を実行し、`brew services restart dojou` を実行します。
3. Yanagi で読みを入力し、Space で候補を表示して確定します。Mozc に戻すには `dojou engine use mozc` を実行して dojou を再起動します。

dojou は起動時に `karukan-imserver` を初期化し、入力コンテキストを切り替えても同じプロセスを再利用します。終了時には標準入力を閉じて Karukan の学習保存を待ちます。現段階で Karukan の変換設定は Karukan 自身の設定ファイルから読み込みます。dojou からの Karukan ライブ変換設定、辞書管理 RPC、学習履歴の管理は今後の対応項目です。

## ローカル辞書

`dojou dict` の全コマンドは稼働中の dojou に接続します。同じ Unix ソケット上の [辞書管理 gRPC API](api/dictionary.proto) を使用します。

UTF-8 の Mozc 互換 TSV を登録できます。各行は読み、表記、品詞、任意のコメントをタブで区切ります。

```sh
dojou dict add project ./project.tsv
dojou dict list
dojou dict sync
dojou dict remove project
dojou dict sync
```

`add` は CLI が開いた TSV をデーモンへ分割送信し、コピーを保存します。TSV 全体の上限は 512 MiB です。`remove` で登録を削除し、`sync` で変換に反映します。

保存先は、デーモンが起動時に環境変数から決めます。

1. `DOJOU_DICTIONARY_DIR` の絶対パス
2. `$XDG_DATA_HOME/dojou/dictionaries/`
3. macOS の既定値 `~/Library/Application Support/dojou/dictionaries/`

`dict list` はデーモンが使っている保存先を標準エラー出力に表示します。以前の CLI で XDG 配下に登録していた辞書を引き継ぐには、Homebrew の `$HOMEBREW_USER_CONFIG_HOME/services/dojou.env`（既定は `~/.homebrew/services/dojou.env`）に次の形式で保存先を指定し、ログインユーザーで `brew services restart dojou` を実行します。

```dotenv
DOJOU_DICTIONARY_DIR=/Users/yourname/.local/share/dojou/dictionaries
```

パスは実際の絶対パスに置き換えてください。

`sync` は稼働中の dojou を通じて Mozc を再読み込みします。登録中の TSV から Mozc のユーザー辞書内にある dojou 管理分を再構築し、他の辞書と学習履歴を保持します。

## Git 辞書

リポジトリの ref と TSV のパスを指定して登録します。取得には dojou デーモンの実行環境で `git` が必要です。認証が必要な場合は、デーモンの実行環境で利用できる認証方法を使います。

```sh
dojou dict add team --git https://example.com/team/dictionaries.git --ref refs/heads/main --path terms.tsv
dojou dict update team
dojou dict list
dojou dict sync
```

`--ref` にブランチ、タグ、または完全なコミット ID を指定できます。同じ内容を再現するには、`dict list` の取得済みコミットを指定します。

`update` は取得と検証に成功した場合だけ保存済み TSV を更新します。`dict list` の `fetched` は取得済みのコミット、`applied` は直近の同期で Mozc に反映したコミットです。同期が未実施、失敗、または中断した場合、適用済みコミットを確認できない項目には `-` を表示します。適用記録は Mozc プロファイルに保存されます。旧バージョンからの更新直後は、次回の `sync` で適用状態を記録します。

## テスト

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 DOJOU_TEST_MOZC=1 go test -count=1 ./...
CGO_ENABLED=0 DOJOU_TEST_KARUKAN=1 go test -count=1 ./internal/adapter/karukan
```

通常のテストでは、共通 API、Mozc Adapter の変換・設定・履歴操作、辞書同期、ソケットの権限と再起動を検証します。`DOJOU_TEST_MOZC=1` を指定すると実際の Mozc LaunchAgent で変換と候補表示も検証します。

### Protobuf の生成

共通スキーマを変更したら、dojou のルートから Go バインディングと隣接する Yanagi チェックアウトの Swift バインディングを更新します。必要なツールは `protoc`、`protoc-gen-go`、`protoc-gen-go-grpc`、`protoc-gen-swift` です。

```sh
protoc -I api --go_out=. --go_opt=module=github.com/dojou-dev/dojou \
  --go-grpc_out=. --go-grpc_opt=module=github.com/dojou-dev/dojou conversion.proto settings.proto engine.proto
protoc -I api --swift_out=../yanagi/app/Sources/YanagiConversionProto \
  --swift_opt=Visibility=Public conversion.proto settings.proto
```

Mozc Adapter 内部の Go 型を再生成する場合は、google/mozc のリビジョン `2b9916deb8204f121a91e6ddad7bf88f0567d706` を用意し、その `src` の絶対パスを `MOZC_SRC` に指定します。

```bash
args=()
for name in commands candidate_window config engine_builder; do
  args+=("--go_opt=Mprotocol/$name.proto=github.com/dojou-dev/dojou/internal/adapter/mozc/wire;wire")
done
protoc -I "$MOZC_SRC" --go_out=. --go_opt=module=github.com/dojou-dev/dojou \
  "${args[@]}" protocol/{commands,candidate_window,config,engine_builder}.proto
```

## ライセンス

dojou 本体は [MIT License](LICENSE) です。Mozc のスキーマから生成した Go コードには [BSD 3-Clause ライセンス](LICENSE-Mozc) が適用されます。dojou のバイナリを配布する際は、配布物または付属文書に `LICENSE-Mozc` を同梱してください。
