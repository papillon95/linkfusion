// 生成 GitHub Release 的说明：下载表和 SHA-256。下载地址用 COS 的（dist/downloads-v<版本>.json），
// 没有就指向 Release 自己的附件。用法：node scripts/release-notes.mjs > notes.md
import fs from 'fs';
import path from 'path';
import crypto from 'crypto';
import { fileURLToPath } from 'url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const VERSION = fs.readFileSync(path.join(ROOT, 'cmd/linkfusion/main.go'), 'utf8').match(/version\s*=\s*"([^"]+)"/)[1];
const files = [
  ['mac', 'Mac（Apple 芯片和 Intel，macOS 13+）', `LinkFusion-${VERSION}.pkg`],
  ['windows-x64', 'Windows 10 / 11（x64）', `LinkFusion-Setup-${VERSION}-windows-amd64.exe`],
  ['windows-arm64', 'Windows 11 ARM', `LinkFusion-Setup-${VERSION}-windows-arm64.exe`],
];
const cosFile = path.join(ROOT, 'dist', `downloads-v${VERSION}.json`);
const cos = fs.existsSync(cosFile) ? JSON.parse(fs.readFileSync(cosFile, 'utf8')) : {};
const gh = `https://github.com/papillon95/linkfusion/releases/download/v${VERSION}/`;
const lines = ['## 下载', '', '| 系统 | 安装包 |', '|---|---|'];
const sums = [];
for (const [k, label, f] of files) {
  lines.push(`| ${label} | [${f}](${cos[k]?.url || gh + f}) |`);
  const p = path.join(ROOT, 'dist', f);
  if (fs.existsSync(p)) sums.push(`${crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex')}  ${f}`);
}
lines.push('', '直接安装即可覆盖旧版，设置会保留。安装包没有 Apple / 微软签名：Mac 第一次要在“系统设置 → 隐私与安全性”里点“仍要打开”；Windows 出现“已保护你的电脑”时点“更多信息 → 仍要运行”。');
lines.push('', '## SHA-256', '', '```', ...sums, '```');
console.log(lines.join('\n'));
