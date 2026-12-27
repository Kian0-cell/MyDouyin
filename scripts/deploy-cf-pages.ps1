param(
    [string]$ProjectName = "xodouyin",
    [string]$R2Bucket = "xodouyin-releases",
    [switch]$CreateBucket
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$DocsDir = Join-Path $RepoRoot "docs"

if (-not (Get-Command npx -ErrorAction SilentlyContinue)) {
    throw "请先安装 Node.js（用于运行 npx wrangler）。"
}

if ($CreateBucket) {
    Write-Host "==> 创建 Cloudflare R2 存储桶：$R2Bucket" -ForegroundColor Cyan
    npx wrangler r2 bucket create $R2Bucket
}

Write-Host "==> 部署 XoDouyin 官网 + Cloudflare Pages Functions (/r2 & /api/latest) 到 $ProjectName" -ForegroundColor Green
Push-Location $RepoRoot
try {
    npx wrangler pages deploy $DocsDir --project-name $ProjectName
    Write-Host ""
    Write-Host "部署完成！请在 Cloudflare Pages 后台 -> Settings -> Bindings 绑定 R2 存储桶：" -ForegroundColor Yellow
    Write-Host "  Variable name: R2_BUCKET"
    Write-Host "  R2 bucket:     $R2Bucket"
    Write-Host "随后即可在客户端「设置 -> 更新加速」填入：https://<你的CF域名>/r2" -ForegroundColor Cyan
} finally {
    Pop-Location
}
