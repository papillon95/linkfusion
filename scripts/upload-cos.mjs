// 把安装包传到腾讯云 COS，打印下载地址、大小和 SHA-256（同时写到 dist/downloads-v<版本>.json）。
//   COS_SECRET_ID=… COS_SECRET_KEY=… node scripts/upload-cos.mjs
// 需要 cos-nodejs-sdk-v5：npm i -g cos-nodejs-sdk-v5，或用 COS_SDK_PATH 指向已有的一份。
// 存储桶和地域可用 COS_BUCKET / COS_REGION 改。
import fs from 'fs';
import path from 'path';
import crypto from 'crypto';
import { createRequire } from 'module';
import { fileURLToPath } from 'url';

const require = createRequire(import.meta.url);
const COS = require(process.env.COS_SDK_PATH || 'cos-nodejs-sdk-v5');
const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const VERSION = fs.readFileSync(path.join(ROOT, 'cmd/linkfusion/main.go'), 'utf8').match(/version\s*=\s*"([^"]+)"/)[1];
const BUCKET = process.env.COS_BUCKET || 'mamahug-1256157831';
const REGION = process.env.COS_REGION || 'ap-guangzhou';
const BASE = `https://${BUCKET}.cos.${REGION}.myqcloud.com/`;
if (!process.env.COS_SECRET_ID || !process.env.COS_SECRET_KEY) throw new Error('缺少环境变量 COS_SECRET_ID / COS_SECRET_KEY');
const cos = new COS({ SecretId: process.env.COS_SECRET_ID, SecretKey: process.env.COS_SECRET_KEY });

const files = {
  'mac': `LinkFusion-${VERSION}.pkg`,
  'windows-x64': `LinkFusion-Setup-${VERSION}-windows-amd64.exe`,
  'windows-arm64': `LinkFusion-Setup-${VERSION}-windows-arm64.exe`,
};
const types = { pkg: 'application/octet-stream', exe: 'application/vnd.microsoft.portable-executable' };
const out = {};
for (const [k, f] of Object.entries(files)) {
  const file = path.join(ROOT, 'dist', f);
  if (!fs.existsSync(file)) throw new Error(`没找到 ${file}，先运行打包脚本`);
  const buf = fs.readFileSync(file);
  const key = `linkfusion/releases/v${VERSION}/${f}`;
  await cos.uploadFile({ Bucket: BUCKET, Region: REGION, Key: key, FilePath: file, SliceSize: 8 * 1024 * 1024,
    ContentType: types[f.split('.').pop()], ContentDisposition: `attachment; filename="${f}"` });
  out[k] = { url: BASE + key, size: buf.length, sha256: crypto.createHash('sha256').update(buf).digest('hex') };
  console.log('已上传', f);
}
fs.writeFileSync(path.join(ROOT, 'dist', `downloads-v${VERSION}.json`), JSON.stringify(out, null, 2));
// 软件启动时读这个文件判断有没有新版本（见 cmd/linkfusion-app/update.go）。
const latest = { version: VERSION, page: 'https://github.com/papillon95/linkfusion/releases/tag/v' + VERSION, downloads: out };
await cos.putObject({ Bucket: BUCKET, Region: REGION, Key: 'linkfusion/latest.json', Body: JSON.stringify(latest, null, 2),
  ContentType: 'application/json; charset=utf-8', CacheControl: 'no-cache' });
console.log('已更新', BASE + 'linkfusion/latest.json');
console.log(JSON.stringify(out, null, 2));
