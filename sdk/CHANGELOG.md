# Changelog

All notable changes to the dtctl SDK (`github.com/Dynatrace/dtctl/sdk`).

Entries follow the [Keep a Changelog](https://keepachangelog.com/) format.

## [0.51.0](https://github.com/Dynatrace/dtctl/compare/sdk/v0.50.1...sdk/v0.51.0) (2026-12-28)


### ⚠ BREAKING CHANGES

* github.com/Dynatrace/dtctl/cmd and every github.com/Dynatrace/dtctl/pkg/* package except pkg/engine can no longer be imported. Use pkg/engine to run commands, or the sdk module's packages (sdk/api/*, sdk/session, sdk/agentmode) for platform APIs.
* DTCTL_EXPERIMENTAL_ACCOUNT/DTCTL_EXPERIMENTAL_SERVE are ignored (use DTCTL_DEVELOPMENT=account,serve or `dtctl config set development.<feature> on`); `apply --share-environment` is removed (apply, then `dtctl share document <id> --environment link,public`); `exec workflow --params` is removed (use --input '<json>'); `exec dql` is removed (use `dtctl query`); pkg/client.NewFromConfigWithOAuth and document.Handler.SetDocumentPublic are removed.
* `-o yaml` output now uses the JSON field names (camelCase, e.g. bucketName, objectId, modificationInfo) instead of lowercased Go field names, omits fields JSON omits, and quotes timestamp strings. Scripts that read YAML keys must use the JSON names. YAML files saved with the old lowercase keys still apply.
* **sdk:** httpclient.APIError.Error() no longer includes Details. SDK consumers that logged or matched on the "API error (N): msg - details" string must read APIError.Details via errors.As.
* command lines that carried ignored input now fail with a usage error: unknown --type/--state/--trigger values, get workflows --trigger, list filters combined with an id, unused positional arguments, and --set variables that the template does not use or that have no value and no default.
* the Go module paths are now github.com/Dynatrace/dtctl and github.com/Dynatrace/dtctl/sdk; importers must update their imports.
* **query:** above the switch point the agent envelope omits `context.measured_bytes` and `context.measured_encoding` and sets `context.streamed: true`. Nothing is serialised for inline emission in that case, so there is no measurement to report; the spill decision is settled by row count alone. Small results are unaffected.
* 401, 403 and 404 responses from SDK calls now exit with 3, 5 and 4 instead of 1, and the agent envelope carries auth_required, permission_denied or not_found with status_code, as documented.
* **inventory:** `dtctl inventory --since <w> --where <f>` is now `dtctl inventory arrivals --scope <f> [--since <w>]`.
* **session:** .dtctl.yaml files that relied on ${VAR_NAME} expansion or inline tokens for auto-discovery will no longer work. Use DTCTL_CONFIG to point at a trusted config file where both features remain supported.
* **translate:** introduce translate verb with lql-to-dql and classic-pipelines subcommands ([#378](https://github.com/Dynatrace/dtctl/issues/378))

### Features

* **account:** add platform token management via Account Management API ([#342](https://github.com/Dynatrace/dtctl/issues/342)) ([dc6e11c](https://github.com/Dynatrace/dtctl/commit/dc6e11c3e448122aeb8b4b791d9feabb31c5f3b1))
* **actions:** add get actions and describe action (development tier) ([#715](https://github.com/Dynatrace/dtctl/issues/715)) ([ee975af](https://github.com/Dynatrace/dtctl/commit/ee975af6d65c819ad06f1cf86644e90a90d6930f))
* **actions:** promote get/describe actions to experimental ([04caa96](https://github.com/Dynatrace/dtctl/commit/04caa966941731271a3d40f27df9fe3239005ebc))
* add account service user management ([#397](https://github.com/Dynatrace/dtctl/issues/397)) ([c2273f8](https://github.com/Dynatrace/dtctl/commit/c2273f8bb7e999e29d5ca7369ffd619592975d28))
* add API spec discovery and a governed HTTP passthrough ([#420](https://github.com/Dynatrace/dtctl/issues/420)) ([038fea2](https://github.com/Dynatrace/dtctl/commit/038fea280b7492073afa7655fef09e390b2c2d81))
* add Feature Management commands ([#915](https://github.com/Dynatrace/dtctl/issues/915)) ([52b370b](https://github.com/Dynatrace/dtctl/commit/52b370b53e002b2a044073806e6234233b4e8f39))
* add OAuth client credentials grant for non-interactive login ([#448](https://github.com/Dynatrace/dtctl/issues/448)) ([7f2a2fb](https://github.com/Dynatrace/dtctl/commit/7f2a2fb5fa9904a8f9459cc4655c6ce4283cf93d))
* add OpenAI Codex CLI as supported agent ([#374](https://github.com/Dynatrace/dtctl/issues/374)) ([ec5cc80](https://github.com/Dynatrace/dtctl/commit/ec5cc8083c6b4e2f31079a917e0fa60b4e18081a))
* add platform management commands (environment, license, license-settings) ([#425](https://github.com/Dynatrace/dtctl/issues/425)) ([62bdfe3](https://github.com/Dynatrace/dtctl/commit/62bdfe3b55aa44b0c299d784216fb15dd083c420))
* add scheduling-rule native resource ([#443](https://github.com/Dynatrace/dtctl/issues/443)) ([#445](https://github.com/Dynatrace/dtctl/issues/445)) ([3ad374d](https://github.com/Dynatrace/dtctl/commit/3ad374d5d15deb5141aac3e901cefb07cd56c00f))
* **appengine:** add get runtime-type-definitions command ([#770](https://github.com/Dynatrace/dtctl/issues/770)) ([8a54c61](https://github.com/Dynatrace/dtctl/commit/8a54c6181c628a436e0fca7fc962d308100bfab7))
* **auth:** offer file token storage once when no keyring exists ([#678](https://github.com/Dynatrace/dtctl/issues/678)) ([7b9bf77](https://github.com/Dynatrace/dtctl/commit/7b9bf773bbf76c9eab7b5d86161a40b09d7ece71))
* **config:** per-context query limits in the config file ([#505](https://github.com/Dynatrace/dtctl/issues/505)) ([0c69d61](https://github.com/Dynatrace/dtctl/commit/0c69d61cd47e9a510e3e592a2582f078d8c8fd5f))
* **document:** add opt-in --create-snapshot to document updates ([#452](https://github.com/Dynatrace/dtctl/issues/452)) ([8f76703](https://github.com/Dynatrace/dtctl/commit/8f767034064ede971b2b87c39c60809a97cadcbe))
* **document:** claim environment shares by id or URL ([#644](https://github.com/Dynatrace/dtctl/issues/644)) ([#649](https://github.com/Dynatrace/dtctl/issues/649)) ([e71722a](https://github.com/Dynatrace/dtctl/commit/e71722a01df45d70b57bd9f9228fa1321eb92701))
* **document:** create and update markdown documents from plain .md files ([#884](https://github.com/Dynatrace/dtctl/issues/884)) ([1e4f655](https://github.com/Dynatrace/dtctl/commit/1e4f65556b0c53f328fd6da56e1c0cb5a59dcc20))
* **document:** resolve and claim documents by shareId (#share= URL fragment) ([#648](https://github.com/Dynatrace/dtctl/issues/648)) ([c068a76](https://github.com/Dynatrace/dtctl/commit/c068a766a6044500b8be5b4a9d14c2b296ed4d8e))
* **engine:** add Envelope and keep the engine's API free of sdk types ([740ee58](https://github.com/Dynatrace/dtctl/commit/740ee580fb4b033660c0b6920681615b99bdc92e))
* **engine:** run an engine under a host-defined command profile ([d24fa4a](https://github.com/Dynatrace/dtctl/commit/d24fa4aa8ed52bf14ab1ae9168bd786341f106f4))
* **exec:** add --sdk-major-versions flag to exec function. ([bd7868a](https://github.com/Dynatrace/dtctl/commit/bd7868a1e6d91b68de1f93e1795b6964176433e2))
* **exec:** add --sdk-major-versions to exec function (APPDEV-20767) ([412a94d](https://github.com/Dynatrace/dtctl/commit/412a94dfed42a162ea761d9db5bf157aaf1baece))
* **exec:** add experimental exec profiling (hotspots, memory) ([#791](https://github.com/Dynatrace/dtctl/issues/791)) ([b8d1047](https://github.com/Dynatrace/dtctl/commit/b8d1047affb4b5af8877018d5a12d9eee99eb706))
* **extension:** add --assets flag and -o zip to describe extension ([#321](https://github.com/Dynatrace/dtctl/issues/321)) ([2c16a9c](https://github.com/Dynatrace/dtctl/commit/2c16a9c107979c44903c18a172b9297973797c5a))
* **extension:** add --feature-set-metrics flag to describe extension ([#325](https://github.com/Dynatrace/dtctl/issues/325)) ([ab44c96](https://github.com/Dynatrace/dtctl/commit/ab44c962fc341e346f2ac3c6ea10aba746345af9))
* **extension:** add update extension command for version activation ([#423](https://github.com/Dynatrace/dtctl/issues/423)) ([#453](https://github.com/Dynatrace/dtctl/issues/453)) ([e5f607e](https://github.com/Dynatrace/dtctl/commit/e5f607e9cddcf73aa144e5ab969ba5bfd6e77027))
* get trash --deleted-since/--deleted-until ([#854](https://github.com/Dynatrace/dtctl/issues/854)) ([7e6100a](https://github.com/Dynatrace/dtctl/commit/7e6100afb1dfe2a7ed65ae2d558176eede6ad54c))
* **get:** align classic-pipelines-translation flag defaults with API v1.41.0 ([#322](https://github.com/Dynatrace/dtctl/issues/322)) ([4e4fcd8](https://github.com/Dynatrace/dtctl/commit/4e4fcd871672c63d48a8a769a47ed8a12589bd92))
* **get:** page lists with --page-key and fetch only the printed page ([aaef8f2](https://github.com/Dynatrace/dtctl/commit/aaef8f2611f4d3cd1169e43fe439e23ef110eac1))
* **inventory:** add --max-result-bytes for discovery probes ([dcb472f](https://github.com/Dynatrace/dtctl/commit/dcb472f21ecced364c497c1f4b36433361270b8c)), refs [#765](https://github.com/Dynatrace/dtctl/issues/765)
* **inventory:** add 'inventory arrivals' for windowed per-signal ingest verification ([#454](https://github.com/Dynatrace/dtctl/issues/454)) ([74db469](https://github.com/Dynatrace/dtctl/commit/74db4694bc3a92f8679b539da893b8fc4e8bc6ff))
* **inventory:** environment data inventory with customizable capability discovery ([#368](https://github.com/Dynatrace/dtctl/issues/368)) ([37e7c6e](https://github.com/Dynatrace/dtctl/commit/37e7c6e58ffc70caf6f7583703f6e21cbb4cd0a8))
* **openpipeline:** add openpipeline-matcher, openpipeline-dql-processor, and preview-processor resources ([#388](https://github.com/Dynatrace/dtctl/issues/388)) ([cdc0c3f](https://github.com/Dynatrace/dtctl/commit/cdc0c3f3ad32e3af9ddfc403a04f30d7ea31a8f7))
* promote the session layer into the sdk and add exec plugin dispatch ([#359](https://github.com/Dynatrace/dtctl/issues/359)) ([0eb42ae](https://github.com/Dynatrace/dtctl/commit/0eb42ae15bc40eb4866b3129583e3a614e1f3c1b))
* **query:** add error position, snippet and fix suggestions to DQL errors ([#598](https://github.com/Dynatrace/dtctl/issues/598)) ([2202ff4](https://github.com/Dynatrace/dtctl/commit/2202ff4d217c4723105bf90d18cbf311b8dbddf9))
* **query:** agent-mode fix, NOT_STARTED polling, and DQL recovery guidance ([#367](https://github.com/Dynatrace/dtctl/issues/367)) ([d35b233](https://github.com/Dynatrace/dtctl/commit/d35b233f46fcef09d0db309d13b3a7baecb4eb30))
* **query:** expose metadata.metrics for timeseries queries via --metadata=metrics ([#326](https://github.com/Dynatrace/dtctl/issues/326)) ([d4e5143](https://github.com/Dynatrace/dtctl/commit/d4e51439e112203dec76cad8f42711f6b0671a0d))
* **query:** live progress bar for long-running queries ([#336](https://github.com/Dynatrace/dtctl/issues/336)) ([d99d56d](https://github.com/Dynatrace/dtctl/commit/d99d56d6057f25e3b65f59c1a4b838f1e741247b))
* **query:** request metric-metadata enrichment so timeseries metrics expose displayName/description/unit ([#330](https://github.com/Dynatrace/dtctl/issues/330)) ([8f7a680](https://github.com/Dynatrace/dtctl/commit/8f7a68078237d08cf39a7d5674b4115f269c48de))
* **query:** stream query results to disk without buffering them ([#633](https://github.com/Dynatrace/dtctl/issues/633)) ([13356bc](https://github.com/Dynatrace/dtctl/commit/13356bc523f1d8c62a91f79a7ef523b461571882))
* reject input that dtctl cannot use ([#837](https://github.com/Dynatrace/dtctl/issues/837)) ([0377ae4](https://github.com/Dynatrace/dtctl/commit/0377ae43da74038b940853e26e76bcaf974a92a8))
* remove deprecated surface before 1.0 ([#857](https://github.com/Dynatrace/dtctl/issues/857)) ([1785a9a](https://github.com/Dynatrace/dtctl/commit/1785a9ad56bdd4ef7b2f67ab50915683e767ffe3))
* repair common DQL habits and guessed commands in agent output ([#672](https://github.com/Dynatrace/dtctl/issues/672)) ([5d72265](https://github.com/Dynatrace/dtctl/commit/5d722654aabfd3794a09a2c3d71f10b4a9a48434))
* **sdk/document:** support writing document labels on create and update ([#395](https://github.com/Dynatrace/dtctl/issues/395)) ([aa9173f](https://github.com/Dynatrace/dtctl/commit/aa9173f950feb54b9129fa943d0c631ef64749ae))
* **sdk:** add anomaly-detector reads and snapshot decoding ([2ffbe2f](https://github.com/Dynatrace/dtctl/commit/2ffbe2f3a6f7d45817631ec6377c7d701f980e3b))
* **sdk:** keep raw response bodies out of APIError.Error() ([#839](https://github.com/Dynatrace/dtctl/issues/839)) ([98de823](https://github.com/Dynatrace/dtctl/commit/98de8236471248faaa1bcf92515fe81f5404c92e))
* **settings:** add --admin-access for objects owned by other users ([#873](https://github.com/Dynatrace/dtctl/issues/873)) ([b3a1e4f](https://github.com/Dynatrace/dtctl/commit/b3a1e4f65eef8046a3b3a21c1dc9e545ae7fea6a))
* **settings:** add --admin-access for objects owned by other users ([#873](https://github.com/Dynatrace/dtctl/issues/873)) ([bdded85](https://github.com/Dynatrace/dtctl/commit/bdded854d8dd783393c503721003cd5712bb56d3))
* **settings:** add --validate-only flag to create, edit, and delete settings commands ([#341](https://github.com/Dynatrace/dtctl/issues/341)) ([7c60c66](https://github.com/Dynatrace/dtctl/commit/7c60c66f2be32d4e86cf3c3b7ac5b001eda3e2df))
* **share:** add --no-notify to suppress share notifications ([#569](https://github.com/Dynatrace/dtctl/issues/569)) ([0786a2d](https://github.com/Dynatrace/dtctl/commit/0786a2de4d55c4bea151cbdbeea7c523de9a7434))
* **share:** share documents with the whole environment ([5dc59cb](https://github.com/Dynatrace/dtctl/commit/5dc59cb59f0e35ea01952a3e71e1ba32f41852b0))
* **share:** share documents with the whole environment ([8ea7f14](https://github.com/Dynatrace/dtctl/commit/8ea7f1482e3e8c70d9559abe65e7a2a8f3cfd18c)), refs [#361](https://github.com/Dynatrace/dtctl/issues/361)
* **stability:** declare and enforce command stability tiers ([#485](https://github.com/Dynatrace/dtctl/issues/485)) ([d7a045b](https://github.com/Dynatrace/dtctl/commit/d7a045b1d32af85957d7ba13fe2c6b1658642efc))
* **stability:** make stable an explicit declaration, not a default ([#540](https://github.com/Dynatrace/dtctl/issues/540)) ([1d845f9](https://github.com/Dynatrace/dtctl/commit/1d845f9ceb5dd3096ab9209a44931f23cfed1421))
* **translate:** introduce translate verb with lql-to-dql and classic-pipelines subcommands ([#378](https://github.com/Dynatrace/dtctl/issues/378)) ([d002440](https://github.com/Dynatrace/dtctl/commit/d0024404d5b7df73d62030be799f9f007da76290))
* **usage:** opt-in local tally of DQL scan volume ([#693](https://github.com/Dynatrace/dtctl/issues/693)) ([f2f4cae](https://github.com/Dynatrace/dtctl/commit/f2f4caec58080782f5042a7bd1fc769bce9d9468))
* **workflow:** add --admin-access for Workflow admin mode ([#700](https://github.com/Dynatrace/dtctl/issues/700)) ([#702](https://github.com/Dynatrace/dtctl/issues/702)) ([8cfb671](https://github.com/Dynatrace/dtctl/commit/8cfb67193b85903120b7df243615d8ced9c1bceb))
* YAML output uses the same field names as JSON ([#861](https://github.com/Dynatrace/dtctl/issues/861)) ([dfec9d5](https://github.com/Dynatrace/dtctl/commit/dfec9d52548dd83da274a6eb8c12b3bf4a0c77dd))


### Bug Fixes

* **actions:** describe actions shows missing approval flag ([#748](https://github.com/Dynatrace/dtctl/issues/748)) ([3daffca](https://github.com/Dynatrace/dtctl/commit/3daffca5621dde0e981dd56f24183d226d69d271))
* **appengine:** support new /sdk-versions response structure ([5bc86e3](https://github.com/Dynatrace/dtctl/commit/5bc86e3ae8ecc82e80ad0fff501a91b15f7645c7))
* **appengine:** support new /sdk-versions response structure ([b8c8a01](https://github.com/Dynatrace/dtctl/commit/b8c8a01489b2be39c1f7648cc0c0c82b47f270ca))
* **auth:** cache OAuth access token to cut ~0.5s off every command ([#363](https://github.com/Dynatrace/dtctl/issues/363)) ([3986117](https://github.com/Dynatrace/dtctl/commit/3986117592960804d43e5d9c39b14b0740c34f98))
* **auth:** fall back to file storage on Windows admin keyring errors (v2) ([#465](https://github.com/Dynatrace/dtctl/issues/465)) ([6d23e9d](https://github.com/Dynatrace/dtctl/commit/6d23e9d4ab520ea4dd579d6f3bc89f4841a23cca))
* **auth:** fall back to file store on macOS keychain write denial (exit status 44) ([#392](https://github.com/Dynatrace/dtctl/issues/392)) ([2694870](https://github.com/Dynatrace/dtctl/commit/26948705bffae30edd94f57d5b47afeea40904a2))
* **auth:** ignore OAuth callbacks that do not carry the login's state ([256fc18](https://github.com/Dynatrace/dtctl/commit/256fc188f0c4f26801d4ea0b67e1242652f606e7))
* **auth:** report the storage backend tokens actually landed in ([#661](https://github.com/Dynatrace/dtctl/issues/661)) ([17686de](https://github.com/Dynatrace/dtctl/commit/17686def7c9e60c941dee3c5641ba66bf7989fa1))
* **auth:** send only account resources to the token endpoint ([#890](https://github.com/Dynatrace/dtctl/issues/890)) ([ab4c5fe](https://github.com/Dynatrace/dtctl/commit/ab4c5feb781fcce145cd5b69fd173d3630a64783)), refs [#779](https://github.com/Dynatrace/dtctl/issues/779)
* **auth:** send resource on the authorization code exchange ([#652](https://github.com/Dynatrace/dtctl/issues/652)) ([dc635ad](https://github.com/Dynatrace/dtctl/commit/dc635ade5e488955e520fca01c3c69b650cfb60c))
* **ci:** harden workflows and clear the two flagged dependency CVEs ([#530](https://github.com/Dynatrace/dtctl/issues/530)) ([7c98775](https://github.com/Dynatrace/dtctl/commit/7c98775fbee2e620440ea3d9b42ef4df9565e86d))
* classify agent errors by type, not by words in the message ([#896](https://github.com/Dynatrace/dtctl/issues/896)) ([49034ac](https://github.com/Dynatrace/dtctl/commit/49034acc14c33e0c9d4478f805d8a3ceede60a25)), refs [#818](https://github.com/Dynatrace/dtctl/issues/818) [#829](https://github.com/Dynatrace/dtctl/issues/829) [#819](https://github.com/Dynatrace/dtctl/issues/819)
* **config:** cap account commands from a discovered .dtctl.yaml at the global level (E5) ([#972](https://github.com/Dynatrace/dtctl/issues/972)) ([c17528d](https://github.com/Dynatrace/dtctl/commit/c17528dcfd3b7b981bd04506e4c28704538623e6))
* **config:** ignore spill.dir from a discovered .dtctl.yaml (I3) ([#971](https://github.com/Dynatrace/dtctl/issues/971)) ([9a86984](https://github.com/Dynatrace/dtctl/commit/9a8698449672ce282a678e3554655401453cd980))
* **config:** ignore the editor preference from a discovered .dtctl.yaml (E1) ([#970](https://github.com/Dynatrace/dtctl/issues/970)) ([0b2eb53](https://github.com/Dynatrace/dtctl/commit/0b2eb5329bff470f4b8379d359d58b8139898777))
* **config:** keep ${VAR} references when rewriting the config file ([#701](https://github.com/Dynatrace/dtctl/issues/701)) ([b7fc538](https://github.com/Dynatrace/dtctl/commit/b7fc538db432ba36921d2628e32cf28e8f135e6c))
* **config:** never overwrite a config file that failed to load ([#891](https://github.com/Dynatrace/dtctl/issues/891)) ([ce6bcfb](https://github.com/Dynatrace/dtctl/commit/ce6bcfb38b1f869f1099bb510303e4c208f60fd8))
* **config:** normalize environment URL scheme on context creation ([#365](https://github.com/Dynatrace/dtctl/issues/365)) ([ce8dbda](https://github.com/Dynatrace/dtctl/commit/ce8dbda6dec2bb76e30c066c4b62cd408cd15542)), refs [#292](https://github.com/Dynatrace/dtctl/issues/292)
* **deps:** bump Go to 1.26.9 and x/net to 0.60.0 (govulncheck) ([#691](https://github.com/Dynatrace/dtctl/issues/691)) ([f799b20](https://github.com/Dynatrace/dtctl/commit/f799b20edc2648052b5f96726e6e9492320762e3))
* **deps:** bump x/net, brotli and klauspost/compress to patched versions ([#758](https://github.com/Dynatrace/dtctl/issues/758)) ([988a473](https://github.com/Dynatrace/dtctl/commit/988a473feab71d9214a3c9cd227e260bed597040))
* **deps:** bumped go version from 1.26.10 to 1.26.11 ([a866958](https://github.com/Dynatrace/dtctl/commit/a866958614b3953a83d3b9d8f0eeed83e49d1ae2))
* **deps:** bumped go version from 1.26.10 to 1.26.11 ([7078299](https://github.com/Dynatrace/dtctl/commit/7078299c5cc8a5e2a23d4bb87b3e3ccb7c91d739))
* **deps:** upgrade Go to 1.26.10  NOISSUE ([#719](https://github.com/Dynatrace/dtctl/issues/719)) ([492b1b9](https://github.com/Dynatrace/dtctl/commit/492b1b94ffb68379db6500a7588da0e2654e468c))
* detect AI agents by the env vars they actually set, in a fixed order ([#622](https://github.com/Dynatrace/dtctl/issues/622)) ([969a9ba](https://github.com/Dynatrace/dtctl/commit/969a9ba34a3800dfc1edee61de9c3a401f30e550))
* **document:** close unintended document content paths ahead of [#725](https://github.com/Dynatrace/dtctl/issues/725) ([#874](https://github.com/Dynatrace/dtctl/issues/874)) ([b892f2f](https://github.com/Dynatrace/dtctl/commit/b892f2f8ce973faf302895eaf7fa4a8fba6a030c))
* **engine:** decode paging and format, and see sdk types in type arguments ([ac6df88](https://github.com/Dynatrace/dtctl/commit/ac6df88f680fc5179118bd86433540ad47def5de))
* escape the resource ids and the colon that [#545](https://github.com/Dynatrace/dtctl/issues/545) left ([#559](https://github.com/Dynatrace/dtctl/issues/559)) ([9a46809](https://github.com/Dynatrace/dtctl/commit/9a46809c4a39fe0235620ca9ea24b249ec6c8fd9))
* extension active status always false and hub-extension-releases returning empty ([#347](https://github.com/Dynatrace/dtctl/issues/347)) ([aa0218a](https://github.com/Dynatrace/dtctl/commit/aa0218af609613a8872fd77272c618db2391bfb9))
* **extension:** fix upload Content-Type — was multipart/form-data, must be application/octet-stream ([#348](https://github.com/Dynatrace/dtctl/issues/348)) ([6e3b7c7](https://github.com/Dynatrace/dtctl/commit/6e3b7c7d60f26552758d0c4b3de1570c271ba831))
* **get:** get app should show correct last modification time ([#339](https://github.com/Dynatrace/dtctl/issues/339)) ([a41e5f0](https://github.com/Dynatrace/dtctl/commit/a41e5f068b62db4941c0dcfeb13ef2086646670e))
* **httpclient:** redact Api-Token and Proxy-Authorization headers in verbose output ([8c1f68b](https://github.com/Dynatrace/dtctl/commit/8c1f68bc693ed58f90f9797488b4a42d16cc0a55))
* **httpclient:** redact credential fields from verbose request and response bodies ([1b868a7](https://github.com/Dynatrace/dtctl/commit/1b868a7a70476031cfcc146e6c9cf7f4e23831c1))
* **httpclient:** redact secrets held in JSON arrays ([95a2295](https://github.com/Dynatrace/dtctl/commit/95a2295ed166ac7f2910234a3d838a17fa6d87cb))
* **httpclient:** redact tokens under any field name and keep request-token in verbose output ([f62bd7a](https://github.com/Dynatrace/dtctl/commit/f62bd7a7698b6fa25d0522bc0d4faa5bc7bfb64c))
* **httpclient:** stop retrying non-idempotent requests on server errors ([#660](https://github.com/Dynatrace/dtctl/issues/660)) ([1ecb564](https://github.com/Dynatrace/dtctl/commit/1ecb56482309768d52c4127fb7ae40e9126dddbe)), refs [#276](https://github.com/Dynatrace/dtctl/issues/276)
* **inventory:** keep sampling past a rung that read nothing ([#811](https://github.com/Dynatrace/dtctl/issues/811)) ([f5e59b0](https://github.com/Dynatrace/dtctl/commit/f5e59b03a8e0c66669cd236f03a2bb9a67819aec))
* **inventory:** make --budget-seconds a deadline, not a post-hoc tally ([#515](https://github.com/Dynatrace/dtctl/issues/515)) ([6045ec4](https://github.com/Dynatrace/dtctl/commit/6045ec4ca8927978a2f1715b8cc9bffdf929e4b8))
* **livedebugger:** query snapshots by revisionUuid with older-facade fallback ([#789](https://github.com/Dynatrace/dtctl/issues/789)) ([910888b](https://github.com/Dynatrace/dtctl/commit/910888b5da77814df4c423f81987f73575aad6d7))
* make the CLI module importable by pinning a real sdk version ([#419](https://github.com/Dynatrace/dtctl/issues/419)) ([d45bde8](https://github.com/Dynatrace/dtctl/commit/d45bde85e5406cef9ea92b6cc656dad1b8e58352))
* map SDK HTTP errors to the documented error codes ([#558](https://github.com/Dynatrace/dtctl/issues/558)) ([573f033](https://github.com/Dynatrace/dtctl/commit/573f033c57d40f2ded2d5fa3a2c44cbc0654ac23))
* paginate direct shares so unshare --all sees every page ([#405](https://github.com/Dynatrace/dtctl/issues/405)) ([81d75bb](https://github.com/Dynatrace/dtctl/commit/81d75bb2f400636a3fa089b0f67b8a6c670d0727))
* parse direct shares from the correct response key and access shape ([#387](https://github.com/Dynatrace/dtctl/issues/387)) ([94c4943](https://github.com/Dynatrace/dtctl/commit/94c4943e8a942c0bf0d82c08fe2c6260ce0e7e0e))
* **profile:** stop a listed subcommand from unlocking its parent ([5994e06](https://github.com/Dynatrace/dtctl/commit/5994e06aeac4d80064532a8449b22a1ea05aab2c))
* **query:** cancel a running query on the backend when the concurrent engine's request ends ([861d098](https://github.com/Dynatrace/dtctl/commit/861d09833b4e070e00545df6d8cfc30e6ef881c8))
* **query:** cancel a running query on the backend when the concurrent engine's request ends ([a0b3b3b](https://github.com/Dynatrace/dtctl/commit/a0b3b3bb2b5b9f215304acb89983837df8741e43))
* **query:** cancel in-flight queries with the caller's context ([#621](https://github.com/Dynatrace/dtctl/issues/621)) ([9412e74](https://github.com/Dynatrace/dtctl/commit/9412e746de4e1e8f202404ff1c7f048137a31e3d))
* **query:** keep array element types in --include-types output ([#741](https://github.com/Dynatrace/dtctl/issues/741)) ([9ab8057](https://github.com/Dynatrace/dtctl/commit/9ab8057e25d8cc417c260a303a786af45f22c509))
* **query:** preserve YAML type field names ([#497](https://github.com/Dynatrace/dtctl/issues/497)) ([d65ddbc](https://github.com/Dynatrace/dtctl/commit/d65ddbc24eaafe9ace7a886ebbb184f8a93e21c7))
* **query:** report failed, cancelled and expired queries as errors ([#560](https://github.com/Dynatrace/dtctl/issues/560)) ([ba384d1](https://github.com/Dynatrace/dtctl/commit/ba384d18b662539b753a2e561b32a8834c96694c))
* **query:** surface grail approximations and notifications ([#636](https://github.com/Dynatrace/dtctl/issues/636)) ([ab5e877](https://github.com/Dynatrace/dtctl/commit/ab5e87708e311890c81b72a1cd3628ede90c2fd3))
* **release:** never tag an old sdk version at a later commit, write the sdk changelog ([88d0721](https://github.com/Dynatrace/dtctl/commit/88d0721cdb0032d407761192e47cc9e096ee01be))
* rewind multipart bodies before a retry ([#398](https://github.com/Dynatrace/dtctl/issues/398)) ([9aa718f](https://github.com/Dynatrace/dtctl/commit/9aa718ff8de281c3e870d9acbaa2a1b8c72f678d))
* **safety:** don't coach agents past a safety block; treat environment data as untrusted (E3) ([#968](https://github.com/Dynatrace/dtctl/issues/968)) ([4bf2945](https://github.com/Dynatrace/dtctl/commit/4bf2945f14960868a10ab08e7c696c7dccc54432))
* **sdk/query:** stream-decode query results to cut peak RSS ([#466](https://github.com/Dynatrace/dtctl/issues/466)) ([#631](https://github.com/Dynatrace/dtctl/issues/631)) ([8feaa1e](https://github.com/Dynatrace/dtctl/commit/8feaa1ecf32502219e1cb761e2a23af0dd5f3a60))
* **sdk:** escape resource ids in URL paths ([#545](https://github.com/Dynatrace/dtctl/issues/545)) ([4149950](https://github.com/Dynatrace/dtctl/commit/41499505ec5ed7d9736c8af542d673089780929b)), refs [#492](https://github.com/Dynatrace/dtctl/issues/492)
* **sdk:** keep the snapshot decoder out of the livedebugger client ([3777482](https://github.com/Dynatrace/dtctl/commit/37774823fdf000356289b3d6e10ccf026ba0dbed))
* **sdk:** register the livedebugger protos under dtctl's own names ([29f799b](https://github.com/Dynatrace/dtctl/commit/29f799be281d8d160e3f9cab3d61861fdfbd5501))
* **segment:** keep the 404 when a segment is not found ([58a5883](https://github.com/Dynatrace/dtctl/commit/58a588332baf18fa421a2431f45c366751bf6475))
* **session:** harden credential engine and local config trust model ([#468](https://github.com/Dynatrace/dtctl/issues/468)) ([2d0c979](https://github.com/Dynatrace/dtctl/commit/2d0c9799455f2a0ae740bdd7f80347c2404ca246))
* **session:** return a pointer into the config from CurrentContextObj ([#614](https://github.com/Dynatrace/dtctl/issues/614)) ([a427c1d](https://github.com/Dynatrace/dtctl/commit/a427c1d575e9cdfb9dd2c2e743074ce453b6675e)), refs [#543](https://github.com/Dynatrace/dtctl/issues/543)
* **settings:** remove --validate-only from delete settings ([#437](https://github.com/Dynatrace/dtctl/issues/437)) ([dc29c23](https://github.com/Dynatrace/dtctl/commit/dc29c23b612ed2b0431c2d84ee1f4245beb43ccb)), refs [#436](https://github.com/Dynatrace/dtctl/issues/436)
* **share:** check who may change visibility or share before calling ([8e5832d](https://github.com/Dynatrace/dtctl/commit/8e5832d6c036e92951e124484a25a419ac35fb81))
* **skills:** stop instructing agents to operate the OS keychain directly ([#474](https://github.com/Dynatrace/dtctl/issues/474)) ([c92c376](https://github.com/Dynatrace/dtctl/commit/c92c376c408c2ecc349a187f93e44f5a6dc762f4))
* **spill:** prune each context's results with its own TTL ([#996](https://github.com/Dynatrace/dtctl/issues/996)) ([05c7552](https://github.com/Dynatrace/dtctl/commit/05c7552619006e96b78fe727c8c322838161dc76))


### Performance

* **inventory:** filter the metric catalog by the definitions' own globs ([#519](https://github.com/Dynatrace/dtctl/issues/519)) ([4582ce6](https://github.com/Dynatrace/dtctl/commit/4582ce656ea233b3b3f129e0419c4c6e8cf9ad15))
* **profile:** match a command against a profile entry without splitting the strings ([c90d00a](https://github.com/Dynatrace/dtctl/commit/c90d00a439ee7f2d1e38495d6795c7fe94f4b4ba))
* **session:** share one http.Transport so server mode reuses upstream connections ([#639](https://github.com/Dynatrace/dtctl/issues/639)) ([50c604c](https://github.com/Dynatrace/dtctl/commit/50c604cb554e4c6ad9298eacf2d763e301722a7c))


### Refactoring

* keep the public Go API to pkg/engine ([c459e95](https://github.com/Dynatrace/dtctl/commit/c459e95351f8d247beb6956aef60bda9340542d1)), refs [#807](https://github.com/Dynatrace/dtctl/issues/807)
* let library helpers use explicit streams, filesystem and environment ([#674](https://github.com/Dynatrace/dtctl/issues/674)) ([cb546b8](https://github.com/Dynatrace/dtctl/commit/cb546b85b4c29e870cfa4e74ec69afa211b94b09))


### Build

* **release:** give the sdk its own version line ([f115f11](https://github.com/Dynatrace/dtctl/commit/f115f112864ecd8fc135aa6ffcb7640f089e6336))


### Documentation

* state supported platform and support model ([#904](https://github.com/Dynatrace/dtctl/issues/904)) ([7775b0b](https://github.com/Dynatrace/dtctl/commit/7775b0bc1cbde53de1d101b1d8e4480ad5a4c137))


### Tests

* **keyring:** stop the test suites from writing into the developer's OS keyring ([#490](https://github.com/Dynatrace/dtctl/issues/490)) ([13890e8](https://github.com/Dynatrace/dtctl/commit/13890e801d9763b98190272a5da0fae50d98e059))
* **settings:** cover admin access in the SDK; tidy comments ([d38d51e](https://github.com/Dynatrace/dtctl/commit/d38d51efd1c4460839ae28c674081e0f44e58764))


### Chores

* **deps:** bump github.com/godbus/dbus/v5 from 5.2.2 to 5.2.4 in /sdk ([#703](https://github.com/Dynatrace/dtctl/issues/703)) ([f032691](https://github.com/Dynatrace/dtctl/commit/f032691c133fe0cdab90d4f1b8a9572b7fe70629))
* **deps:** bump github.com/stretchr/testify from 1.11.1 to 1.12.1 in /sdk ([#431](https://github.com/Dynatrace/dtctl/issues/431)) ([214d7ee](https://github.com/Dynatrace/dtctl/commit/214d7eeddce997e15928080b843c1c7d080b26e5))
* **deps:** bump golang.org/x/net from 0.54.0 to 0.55.0 in /sdk ([#335](https://github.com/Dynatrace/dtctl/issues/335)) ([94b46e8](https://github.com/Dynatrace/dtctl/commit/94b46e8b0cbfacfce1d5883c332ed973dc372dac))
* **deps:** bump golang.org/x/net to v0.64.0 and Go to 1.26.12 ([f7d53f1](https://github.com/Dynatrace/dtctl/commit/f7d53f105a926d320931b4f3a645547848be1c35))
* **deps:** bump golang.org/x/sys from 0.46.0 to 0.47.0 in /sdk ([#364](https://github.com/Dynatrace/dtctl/issues/364)) ([e2f1170](https://github.com/Dynatrace/dtctl/commit/e2f1170ea705378d494ed85d659ddc72c3cd98eb))
* **deps:** bump golang.org/x/sys from 0.47.0 to 0.48.0 in /sdk ([#458](https://github.com/Dynatrace/dtctl/issues/458)) ([c0faf1d](https://github.com/Dynatrace/dtctl/commit/c0faf1d5d1b9b54f78102777c2f2bfe10e4463f2))
* **deps:** bump golang.org/x/sys from 0.48.0 to 0.49.0 in /sdk ([#683](https://github.com/Dynatrace/dtctl/issues/683)) ([088e55e](https://github.com/Dynatrace/dtctl/commit/088e55e2687dda79cfdeaf2225b3d0dff5eec113))
* **deps:** bump golang.org/x/sys from 0.49.0 to 0.50.0 in /sdk ([eda96fd](https://github.com/Dynatrace/dtctl/commit/eda96fd4c6347a0de440674e4e5522bb81e94a36))
* merge release v0.48.0 back into main ([a325706](https://github.com/Dynatrace/dtctl/commit/a3257062f6f56b1896eef8d8a00637242eba3b60))
* move module path and URLs to the Dynatrace org ([#740](https://github.com/Dynatrace/dtctl/issues/740)) ([d273c7f](https://github.com/Dynatrace/dtctl/commit/d273c7f1159b800233ed2af669047a1ab0a436c2))
* release main ([#954](https://github.com/Dynatrace/dtctl/issues/954)) ([4afdb29](https://github.com/Dynatrace/dtctl/commit/4afdb2953a59455b924e3c3dfebf83561ab2fbb1))
* release main ([#997](https://github.com/Dynatrace/dtctl/issues/997)) ([a9abf28](https://github.com/Dynatrace/dtctl/commit/a9abf281feb8c58dab073ab6d2dccfa2f9d0032f))
* replace deprecated reflect.Ptr with reflect.Pointer ([#456](https://github.com/Dynatrace/dtctl/issues/456)) ([ed44692](https://github.com/Dynatrace/dtctl/commit/ed44692bb620337a0f990890ebdb6ed52883cab4))

## [0.50.1] - 2026-12-28

### Changed

- `sdk/session` — A safety refusal suggests asking the user to run the operation in a context whose level allows it, naming that level, instead of "Switch to a context with write permissions", which an agent read as an instruction to switch itself.

- `sdk/session` — A discovered local `.dtctl.yaml` is trusted less: its `development` opt-ins, editor preference, `spill.dir` and `spill.ttl` are ignored in favour of the global config's, and account-plane commands are capped at the global level of the same account UUID (readonly when no global context names it).

### Added

- `sdk/session` — `Config.GetEditor` returns the editor preference, the global one for a local config. `Config.EffectiveAccountSafetyLevel` reports the level for an account-plane command. `Config.SpillRetentionTTLs` returns the spill TTL of each context, from the trusted config.

- `sdk/httpclient` — `IsSensitiveHeader` reports whether a header's value is redacted in debug output; the `sdk/httpclient` and `sdk/session` verbose loggers share it.

### Fixed

- `sdk/httpclient`, `sdk/session` — Verbose request and response logs (level 2+) redact credential fields in JSON and form-encoded bodies, including string arrays under a secret-named member and Dynatrace tokens under any field name, and the `Api-Token` and `Proxy-Authorization` headers. They used to print bodies verbatim.

- `sdk/session` — The OAuth login acts only on a loopback callback that carries the flow's state (compared in constant time), so another page in the browser can no longer end the login.

- `sdk/session` — Each context's spilled results are pruned with that context's `spill.ttl`, not with the TTL of whichever run happens to prune.

## [0.50.0] - 2026-12-18

### Changed

- **The SDK has its own version line.** It is no longer tagged in lockstep with the dtctl CLI: it is released, from the same release PR, only when `sdk/` changed, and the root module requires the matching `sdk/vX.Y.Z`. It stays at v0, so a breaking change bumps the minor version and is listed here. `sdk.Version` reports the SDK's own version; it had been stuck at `0.2.0`. dtctl's own `pkg/*` packages are now internal, so the SDK is the supported way to reach platform APIs from Go (see `README.md`).

- `sdk/api/appengine` — Listing functions returns each app's functions sorted by name, instead of in a different order on every call.

- `sdk/httpclient`, `sdk/session` — Verbose request logs (level 2+) redact Feature Management SDK key secrets in URLs and bodies, keeping the key's public identifier so a log still says which key was involved.

### Added

- `sdk/api/featuremanagement` — Client for the public Feature Management API (`/platform/feature-management/v0.1`): projects, release stages, features and their flags, targeting, context attributes, SDK keys and overrides, read and write. Methods are named after the API's operationIds (`ListProjects`, `GetProject`), and the hand-written types take the shape generated code would, so generated code can replace them without renaming anything a caller uses.

- `sdk/session` — `Context.FeatureManagement` (`FeatureManagementSettings`) holds a context's default Feature Management project, stored under `feature-management:` in the config. `Config.FMProject` returns it for the current context, or `""`.

- `sdk/httpclient` — `KeyPager`, `KeyPage`, `Cursor` and `PageResult`: key-based paging that fetches the next page only while it still needs items, checks the context before every request, and returns a `Cursor` where it stopped, so a list can be continued later. `RedactSecrets` removes the credentials that travel in URLs and bodies from debug output.

- `sdk/api/document`, `sdk/api/slo`, `sdk/api/iam`, `sdk/api/settings`, `sdk/api/extension`, `sdk/api/hub` — A page variant of each key-paged list: `ListPage` (documents, trash, SLOs, extensions), `ListUsersPage`, `ListGroupsPage`, `ListObjectsPage`, `ListMonitoringConfigurationsPage`, `ListExtensionsPage` and `ListExtensionReleasesPage`. Each takes a `Cursor` and a limit and returns one page; a limit below the chunk size asks the API for pages of that size. The existing `List` functions run on them and send the same requests as before.

- `sdk/api/anomalydetector` — Lists and gets custom Davis anomaly detectors (settings objects of `builtin:davis.anomaly-detectors`), decoded into their common fields, on top of `sdk/api/settings`. `FromSettingsObject` decodes a single object.

- `sdk/api/livedebugger/snapshot` — `DecodeRecords(records, simplify)` decodes the protobuf `snapshot.data` of Live Debugger snapshot records returned by DQL. It is a package of its own, so importing `sdk/api/livedebugger` does not link the protobuf types. Those are generated into `sdk/proto/livedebugger` under the proto package `dtctl.sdk.livedebugger`, so a program that links them with dtctl 0.49.0 or older, which registers the same messages under `com.rookout`, does not panic at startup.

- `sdk/agentmode` — `ResponseContext` gains `Truncated`, `NextPageKey`, `Next` and `Format`, the envelope fields a host needs to tell a bounded result, follow a paged list and parse an `-o auto` result.

### Fixed

- `sdk/api/segment` — A 404 wraps the `*httpclient.APIError` in `ErrNotFound` instead of replacing it, so callers see the status again (`errors.As`). `errors.Is(err, ErrNotFound)` still holds.

### Dependencies

- Go 1.26.12 and `golang.org/x/net` v0.64.0, fixing `govulncheck` findings. `google.golang.org/protobuf` v1.36.12 is a direct dependency.

## 0.3.0 to 0.49.0

### Changed

- **Versioning is now aligned with the dtctl CLI.** The SDK is tagged `sdk/vX.Y.Z` at the same commit as the CLI's `vX.Y.Z`, so the next release jumps from `0.2.0` to the CLI's version rather than to `0.3.0`. Nothing about the API changes; the alignment is what makes the CLI module's dependency on the SDK resolvable for external importers (see `docs/dev/SERVICE_ENGINE_DESIGN.md`). A new tag therefore appears on every CLI release, whether or not `sdk/` changed — this file remains the record of what actually moved.

- `sdk/api/extension` — An HTTP 403 now wraps the `*httpclient.APIError` (`errors.As` finds it, `errors.Is(err, httpclient.ErrForbidden)` holds) instead of discarding it, and the error text gains the API error as a suffix: `access denied to extension "x": API error (403): …`.

### Added

- `sdk/inventory` — Environment data-inventory discovery engine: capabilities present/absent/unknown with cited evidence, live entity census, buckets, data-object catalog partition, and a budgeted discovery battery. Execution-agnostic — every query runs through a caller-supplied `Runner` interface, so backend services can embed discovery with their own DQL client. Definitions parsing is byte-based (`ParseDefinitions`); file loading stays in the CLI layer. Definition sets constructed in Go (bypassing `ParseDefinitions`) are checked by `ValidateDefinitions`, which `Discover` runs up front — a malformed or nil definition fails fast instead of being silently skipped.

- `sdk/api/query` — `ExecuteRequest.PollingPromiseSeconds` field maps to the new `pollingPromiseSeconds` body parameter on `query:execute`, instructing the backend to auto-cancel a running query if the client does not poll within the specified number of seconds. `Handler.ExecuteAndPoll` defaults the field to 5 seconds when the caller leaves it unset; a caller-supplied non-zero value is preserved.

- `sdk/api/document` — `Handler.MakeDocumentPublic` and `Handler.MakeDocumentPrivate` set a document's visibility through the Document API's `:makePublic` / `:makePrivate` actions, which take no locking version and are a no-op when the document is already in that state.

- `sdk/api/document` — `DocumentMetadata.IsReshareable` (`*bool`, nil when the API omits it) says whether users with write access may share the document.

- `sdk/inventory` — `SampledOf` reads from a query response's Grail metadata whether the environment applied sampling, which is what a `Runner` puts in `RunResult.Sampled`. It joins `ColumnTypesOf` and `FirstTruncationCause` as the third field a `Runner` should fill through a helper. A `Runner` that leaves the field unset loses the sampled recovery of a scan-capped signal, which then stays `unknown`.

- `sdk/session` — `ErrConfigNotFound`: config loading wraps it when the file does not exist, so a caller can tell a missing file (`errors.Is`) from one that exists but could not be read, and start a new config only for the former. The error text is unchanged. `ResolveEnvironment(raw, local)` returns the environment URL the loader makes of a context's unexpanded `environment` value, under the rules of a trusted file or of an auto-discovered `.dtctl.yaml`.

- `sdk/session` — Typed errors, so a caller can classify a failure without reading its message: `ErrNoCurrentContext` (`errors.Is`), `ContextNotFoundError`, `TokenRefreshError` and `ConfigError` (`errors.As`). `ConfigError` marks a config that loaded but cannot be used as written: an auto-discovered `.dtctl.yaml` whose environment did not resolve or is not a Dynatrace origin, or that may not use the token it names, and a token missing from a sealed config. `CurrentContextObj`, `GetContext`, `DeleteContext`, `NewClientFromConfig`, token lookup and token refresh now return them. The error text is unchanged.

- `sdk/httpclient` — `TimeoutError` and `Timeoutf`: an operation that gave up because its time budget ran out. It implements `Timeout() bool` like `net.Error`. `sdk/api/analyzer` (execution wait), `sdk/api/previewprocessor` (HTTP 408) and `sdk/session` (refresh lock, keyring prompt) return it. The error text is unchanged.

### Fixed

- `sdk/inventory` — The sampled recovery of a scan-capped signal (`Discover` in windowed mode) changes as follows. A rung that comes back without the sampled flag and matched nothing no longer ends the walk, and a refusal met after a thin hit keeps that hit. A sampled hit is dated by the newest record any response of the walk matched, the capped probe's included, and against a clock reading taken before the rung that returned it. A hit of fewer than 30 sampled records is never `stale`: it is `live` or `unknown`, and the `unknown` keeps `Records`, `SamplingRatio` and `RecordsSampled`. The evidence no longer says the environment does not support sampling after a rung that was flagged as sampled or after an unflagged rung cut short by something other than the scan limit. The wrong-scope note is not added when any signal carries a count. The walk keeps the thickest hit it made, ends at a thin hit once a record inside the stale threshold has been seen, and appends the reason to the evidence when a rung failed or the query budget refused it. A sampling bias below one second is neither printed nor used to withhold a verdict. A count a `Runner` hands over as `json.Number` is read instead of counted as zero.

### Deprecated

- `sdk/api/document` — `Handler.SetDocumentPublic`: use `MakeDocumentPublic`. It now calls `:makePublic` and ignores its version argument, instead of sending the deprecated `isPrivate` field of `PATCH /documents/{id}`, so it no longer returns `ErrVersionConflict`.

## [0.2.0] - 2026-05-16

### Added

- `sdk/api/` — Typed Go clients for 16 Dynatrace REST APIs, each with CRUD operations, pagination, and structured error handling:
  `analyzer`, `appengine`, `bucket`, `copilot`, `document`, `edgeconnect`, `extension`, `hub`, `iam`, `livedebugger`, `notification`, `query`, `segment`, `settings`, `slo`, `workflow`.

### Changed

- `sdk/httpclient` — Logger is now wired through the HTTP client; callers can inject a `Logger` to get request-level debug output.

### Dependencies

- Bump go-resty to v2.17.2, godbus to v5.2.2, go-keyring to v0.2.8.
- Bump golang.org/x/net.

## [0.1.0] - 2026-05-09

### Added

- `sdk/urls` — Dynatrace environment URL validation and correction.
- `sdk/auth` — Token type detection and classification.
- `sdk/httpclient` — HTTP client with retry, typed errors, and pagination.
- `sdk/agentmode` — AI agent detection and structured JSON envelope.
- `sdk/credstore` — OS keyring and file-based credential storage.
