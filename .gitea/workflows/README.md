这个目录刻意不放流水线。

CI、nightly 与发布都在 GitHub 上跑（`.github/workflows`）。Gitea 在仓库没有 `.gitea/workflows`
时会改跑 `.github/workflows`，把同一套检查在自建 runner 上再跑一遍；留着这个目录就不会。

agentred 由 `make agentred-deploy` 手动部署。
