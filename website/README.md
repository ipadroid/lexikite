# LexiKite 官网

简体中文官网和图文用户手册。参考 FleetKite：Next.js 静态导出 Fumadocs / MDX，用 GitHub Actions 构建，再通过 Wrangler 上传到 Cloudflare Pages。**这里不是 LexiKite 应用**，不会上传应用构建、Go 后端、SQLite、私有仓库源码或任何用户数据。

## 本地构建

需要 Node.js 22 和 npm。

```sh
cd website
npm ci
npm run dev
npm run build
npm run test:export
```

页面源文件在 `app/`；手册和目录在 `content/docs/`。构建产物仅在 `out/`，搜索索引为 `out/api/search`，由浏览器本地查询。截图放在 `public/screenshots/`：`practice.webp` 来自已公开的 NexDev 展示图，是实际练习页面的演示账号截图，不是产品原型。`login.webp` 来自公开应用未登录页面，未填入账号信息，验证码图像未显示。补图要先确认账户、数据和资源都适合公开。

## GitHub → Cloudflare Pages

1. 建立或选用 Direct Upload 类型的 Pages 项目 `lexikite`，生产分支设为 `main`。
2. 在 LexiKite 仓库的 Actions secrets 添加 `CLOUDFLARE_ACCOUNT_ID` 与具备目标账户 Pages 写入权限的 `CLOUDFLARE_API_TOKEN`。不在仓库、产物或聊天中提交密钥。
3. `.github/workflows/website.yml` 对网站变动构建及检查；PR 只构建，只有 `main` 的推送或在 `main` 手动运行的工作流可发布。未配置密钥时只保留可手动上传的 Actions 静态产物。
4. 发布后验收首页、文档深链接、中文搜索、截图及移动端。若要手动发版，在 `website/` 已构建并验收后，用 `npx --yes wrangler@4 pages deploy --branch=main`；Wrangler 从 `wrangler.toml` 读取项目与输出目录。

应用独立部署。官网的「打开应用」指向 NexDev 公开的体验入口，不会通过 Pages 代理或迁移应用。

补充的操作图解来自实际 Web 前端的隔离构建，以演示家庭、卡片和进度数据驱动，未使用真实账户或学习记录。
