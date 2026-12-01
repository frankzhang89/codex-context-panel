// Local test fixture for the production MCP App. Only synthetic sessions are served.
import http from 'node:http'
import {spawn} from 'node:child_process'
import {createInterface} from 'node:readline'
import {mkdtemp,mkdir,writeFile,readFile,appendFile} from 'node:fs/promises'
import {tmpdir} from 'node:os'
import {join,resolve} from 'node:path'
import {randomUUID} from 'node:crypto'
const root=await mkdtemp(join(tmpdir(),'panel-check-'))
const logs=join(root,'sessions');await mkdir(logs)
for(const name of ['responses','mixed'])await writeFile(join(logs,'rollout-'+name+'.jsonl'),(await readFile(new URL('../testdata/rollout-'+name+'.jsonl',import.meta.url),'utf8')).trimEnd()+'\n')
const child=spawn(resolve(process.argv[2]),[],{env:{...process.env,CODEX_CONTEXT_LOG_ROOT:root,CODEX_CONTEXT_DATA:join(root,'index')},stdio:['pipe','pipe','inherit']})
let seq=0
const pending=new Map()
for(const stream of [createInterface({input:child.stdout})])stream.on('line',line=>{const msg=JSON.parse(line);const cb=pending.get(msg.id);if(cb){pending.delete(msg.id);msg.error?cb.reject(Error(msg.error.message)):cb.resolve(msg.result)}})
function rpc(method,params){return new Promise((resolve,reject)=>{const id=++seq;pending.set(id,{resolve,reject});child.stdin.write(JSON.stringify({jsonrpc:'2.0',id,method,params})+'\n')})}
await rpc('initialize',{protocolVersion:'2025-11-25',capabilities:{},clientInfo:{name:'panel-check',version:'1'}})
child.stdin.write('{"jsonrpc":"2.0","method":"notifications/initialized"}\n')
const html=(await rpc('resources/read',{uri:'ui://codex-context-panel/dashboard'})).contents[0].text
const prefix='/'+randomUUID()+'/'
// Record completed writes and compare them with the browser's first render of each total.
const times=[]
let started=false
async function burst(){for(let i=1;i<=100;i++){const payload={thread_id:'sample',turn_id:'T2',response_id:'bench-'+i,usage:{total_tokens:1}}
 await appendFile(join(logs,'rollout-responses.jsonl'),JSON.stringify({timestamp:new Date().toISOString(),type:'token_usage_record',payload})+'\n')
 times.push(Date.now());await new Promise(r=>setTimeout(r,35))}}
const parent=`<!doctype html><html lang="en"><meta charset=utf-8><title>Context Monitor integration check</title><style>body{margin:0;font:14px system-ui}iframe{width:100%;height:88vh;border:0}button,output{margin:8px}</style><button id="run">Measure 100 appends</button><output></output><iframe src="panel"></iframe><script>
const frame=document.querySelector('iframe'), out=document.querySelector('output')
addEventListener('message',async ev=>{const m=ev.data;if(ev.source!==frame.contentWindow||ev.origin!==location.origin||m?.jsonrpc!=='2.0'||m.id==null)return
try{let result;if(m.method==='ui/initialize'){result={protocolVersion:m.params.protocolVersion,hostInfo:{name:'local-test',version:'1'},hostCapabilities:{serverTools:{}},hostContext:{displayMode:'inline'}}}
else if(m.method==='tools/call'){result=await (await fetch('rpc',{method:'POST',body:JSON.stringify(m.params)})).json()}else{throw Error('Unsupported '+m.method)}
ev.source.postMessage({jsonrpc:'2.0',id:m.id,result},ev.origin)}catch(e){ev.source.postMessage({jsonrpc:'2.0',id:m.id,error:{code:-32000,message:String(e)}},ev.origin)}})
document.querySelector('button').onclick=async e=>{const hero=()=>Number((frame.contentDocument.querySelector('.hero strong')?.textContent||'').replace(/[^0-9]/g,''))
if(hero()!==5450){out.textContent='Open Overview and clear the filters first.';return}
e.target.disabled=true;await fetch('start',{method:'POST'});let previous=0;const observations=[]
function observe(){const count=hero()-5450;const now=Date.now();if(count>previous){while(previous<count){observations.push(now);previous++}}if(previous>=100){fetch('finish',{method:'POST',body:JSON.stringify(observations)}).then(r=>r.text()).then(v=>out.textContent=v)}else requestAnimationFrame(observe)}requestAnimationFrame(observe)}
</script></html>`
const srv=http.createServer(async(req,res)=>{try{const path=req.url.slice(prefix.length);if(!req.url.startsWith(prefix)){res.writeHead(404).end();return}
 if(req.method==='GET'&&(path===''||path==='panel')){res.setHeader('Content-Type','text/html; charset=utf-8');res.end(path?html:parent);return}
 if(req.method!=='POST'||req.headers.origin!=='http://'+req.headers.host){res.writeHead(403).end();return}
 let data='';for await(const chunk of req){data+=chunk;if(data.length>8192)throw Error('oversize')}
 if(path==='rpc'){const args=JSON.parse(data);if(!['get_status','get_turn','get_session','get_overview','list_sessions'].includes(args.name))throw Error('unexpected tool');res.end(JSON.stringify(await rpc('tools/call',args)));return}
 if(path==='start'&&!started){started=true;res.end('ok');await burst();return}
 if(path==='finish'){const samples=JSON.parse(data);if(samples.length!==100||times.length!==100)throw Error('incomplete measurement');const deltas=times.map((t,i)=>samples[i]-t).sort((a,b)=>a-b);const result='100 appends · P95 '+deltas[94]+' ms';console.log(result);res.end(result);return}
 res.writeHead(404).end()}catch(err){res.writeHead(500).end(String(err))}})
srv.listen(0,'127.0.0.1',()=>console.log('http://127.0.0.1:'+srv.address().port+prefix))
process.on('SIGINT',()=>{child.stdin.end();srv.close();process.exit()})
