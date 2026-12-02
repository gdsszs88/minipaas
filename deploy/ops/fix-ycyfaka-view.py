import os, re, shutil, time, glob

ROOT = '/var/www/html'
ts = time.strftime('%Y%m%d-%H%M%S')
bkdir = f'/data/backups/ycyfaka-view-{ts}'


def save(path):
    dst = os.path.join(bkdir, os.path.relpath(path, ROOT))
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    shutil.copy2(path, dst)


# 1) 控制台「官方公告」整块删除（公告内容由前端 JS 异步拉取，删区块即不再显示）
p = f'{ROOT}/app/View/Admin/Dashboard/Index.html'
s = open(p, encoding='utf-8').read()
save(p)
new, n1 = re.subn(r'[ \t]*<!--begin::Announcements-->.*?<!--end::Announcements-->\n?', '', s, flags=re.S)
open(p, 'w', encoding='utf-8').write(new)
print('公告区块删除:', n1)

# 2) 侧栏左下角版本角标（3.8.6 [Latest]）整块删除
p = f'{ROOT}/app/View/Admin/Header.html'
s = open(p, encoding='utf-8').read()
save(p)
new, n2 = re.subn(r'[ \t]*<div class="menu-item">\s*<a class="menu-update">.*?</a>\s*</div>\n?', '', s, flags=re.S)
open(p, 'w', encoding='utf-8').write(new)
print('版本角标删除:', n2)

# 3) 品牌字样 异次元 -> FK
pats = [
    'assets/lang/*.json',
    'assets/admin/js/_admin.js',
    'assets/admin/js/dict.js',
    'assets/user/css/glass.css',
    'app/Util/Waf.php',
    'app/View/LegalTerms.html',
    'app/View/Install.html',
]
targets = []
for pat in pats:
    targets += glob.glob(os.path.join(ROOT, pat))

total = 0
for p in sorted(set(targets)):
    s = open(p, encoding='utf-8', errors='surrogateescape').read()
    c = s.count('异次元')
    if not c:
        continue
    save(p)
    open(p, 'w', encoding='utf-8', errors='surrogateescape').write(s.replace('异次元', 'FK'))
    total += c
    print('  替换 %2d 处: %s' % (c, os.path.relpath(p, ROOT)))

print('异次元 -> FK 合计:', total)
print('备份目录:', bkdir)
