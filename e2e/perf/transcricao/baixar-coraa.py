# Baixa só os WAV de um trecho contínuo do SP2010 (teste do CORAA v1.1) de dentro do test.zip, por pedidos de faixa (sem baixar os 2,4 GB).
import csv, io, sys, urllib.request, zipfile, os
URL = 'https://huggingface.co/datasets/gabrielrstan/CORAA-v1.1/resolve/main/test.zip'
meta, first, words_wanted, out = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), sys.argv[4]

class Faixa(io.RawIOBase):
    def __init__(self, url):
        req = urllib.request.Request(url, method='HEAD')
        r = urllib.request.urlopen(req, timeout=60)
        self.url, self.size, self.pos = r.geturl(), int(r.headers['Content-Length']), 0
        self.cache = {}
    def seekable(self): return True
    def readable(self): return True
    def tell(self): return self.pos
    def seek(self, off, whence=0):
        self.pos = off if whence == 0 else self.pos + off if whence == 1 else self.size + off
        return self.pos
    def readinto(self, b):
        n = min(len(b), self.size - self.pos)
        if n <= 0: return 0
        req = urllib.request.Request(self.url, headers={'Range': 'bytes=%d-%d' % (self.pos, self.pos + n - 1)})
        data = urllib.request.urlopen(req, timeout=120).read()
        b[:len(data)] = data
        self.pos += len(data)
        return len(data)

rows = [r for r in csv.DictReader(open(meta)) if r['dataset'] == 'SP2010']
start = next(i for i, r in enumerate(rows) if int(r['file_path'].split('/')[-1].split('_')[0]) >= first)
chosen, words = [], 0
for r in rows[start:]:
    chosen.append(r); words += len(r['text'].split())
    if words >= words_wanted: break
z = zipfile.ZipFile(io.BufferedReader(Faixa(URL), buffer_size=1 << 20))
names = {n.split('/')[-1]: n for n in z.namelist()}
os.makedirs(out, exist_ok=True)
with open(os.path.join(out, 'segmentos.csv'), 'w', newline='') as f:
    w = csv.writer(f); w.writerow(['arquivo', 'texto'])
    for r in chosen:
        base = r['file_path'].split('/')[-1]
        data = z.read(names[base])
        open(os.path.join(out, base), 'wb').write(data)
        w.writerow([base, r['text']])
print(len(chosen), 'segmentos', words, 'palavras')
