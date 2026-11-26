"""Run against a fresh, disposable database. Capture real HTTP latency."""
import json
import os
import platform
import random
import re
import statistics
import subprocess
import threading
import time
import urllib.request
from pathlib import Path
BIN=str(Path('backfill.exe' if os.name=='nt' else 'backfill').resolve())
def command(*args):
    return subprocess.check_output([BIN,*args],text=True).strip()
def order(i,writer='old',value=None):
    url=f'http://127.0.0.1:8074/order?id={i}&writer={writer}'
    data=json.dumps(value).encode() if value else None
    with urllib.request.urlopen(urllib.request.Request(url,data=data),timeout=3) as r:
        return json.load(r) if data is None else r.status
def exercise():
    command('seed')
    server=subprocess.Popen([BIN,'serve'])
    stop=threading.Event()
    phase=['before']
    samples={name:[] for name in ('before','during','after')}
    failures=[]
    def traffic():
        rng=random.Random(42)
        while not stop.is_set():
            label=phase[0]
            start=time.perf_counter()
            try:
                i=rng.randint(2,20000)
                order(i,'new' if i%2 else 'old',{'city':f'Edit {i}','zip':'TEST'})
                order(i)
                samples[label].append((time.perf_counter()-start)*1000)
            except Exception as e:
                failures.append(str(e))
            stop.wait(.01)
    worker=threading.Thread(target=traffic)
    runner=None
    try:
        for _ in range(100):
            try:
                order(1)
                break
            except OSError:
                time.sleep(.05)
        worker.start()
        time.sleep(1)
        phase[0]='during'
        runner=subprocess.Popen([BIN,'run'])
        for _ in range(100):
            checkpoint=int(re.search(r'checkpoint=(\d+)',command('status'))[1])
            if checkpoint:break
            time.sleep(.01)
        assert 0<checkpoint<20000
        contender=subprocess.run([BIN,'run'],capture_output=True,text=True)
        assert contender.returncode and 'another backfill' in contender.stderr
        runner.kill()
        runner.wait()
        value={'city':'Edited while paused','zip':'R2C'}
        order(1,value=value)
        command('run')
        assert command('verify')=='mismatches=0'
        command('cutover')
        assert order(1)==value
        order(1,'new',{'city':'After cutover','zip':'R3C'})
        command('rollback')
        assert order(1)['city']=='After cutover'
        phase[0]='after'
        time.sleep(1)
    finally:
        if runner and runner.poll() is None:
            runner.kill();runner.wait()
        stop.set()
        if worker.ident:worker.join()
        server.terminate();server.wait()
    assert not failures,failures
    result=dict(commit=subprocess.check_output(['git','rev-parse','HEAD'],text=True).strip(),platform=platform.platform(),
        processor=platform.processor(),rows=20000,paused_at=checkpoint,mismatches=0,errors=len(failures),latency={})
    for name,values in samples.items():
        result['latency'][name]=dict(write_read_pairs=len(values),p50_ms=statistics.median(values),
            p95_ms=sorted(values)[int(.95*(len(values)-1))])
    print(json.dumps(result,indent=2))
if __name__=='__main__':
    exercise()

