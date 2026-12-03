const fs = require('fs');
const path = require('path');
const { execFileSync } = require('child_process');

const root = path.join(__dirname, '..');
const runtime = path.join(root, 'runtime');
const nodeName = process.platform === 'win32' ? 'node.exe' : 'node';
const target = path.join(runtime, nodeName);
const archive = path.join(runtime, 'node.tar.gz');

fs.mkdirSync(runtime, { recursive: true });
if (path.resolve(process.execPath) !== path.resolve(target)) {
    fs.copyFileSync(process.execPath, target);
    console.log('Copied ' + process.execPath + ' -> runtime/' + nodeName);
}

const tar = process.platform === 'win32'
    ? path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'tar.exe')
    : 'tar';
execFileSync(tar, ['-czf', archive, '-C', runtime, nodeName], { stdio: 'inherit' });

const mb = (fs.statSync(archive).size / 1024 / 1024).toFixed(2);
console.log('runtime/' + path.basename(archive) + ': ' + mb + ' MB');
