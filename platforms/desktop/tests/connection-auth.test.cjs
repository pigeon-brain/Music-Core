const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path'),https=require('node:https'),http=require('node:http'),{execFileSync}=require('node:child_process');
const transport=require('../connection-http.cjs'),subsonic=require('../subsonic-client.cjs'),{Connections}=require('../connections.cjs');
test('legacy UTF8 auth, API key and explicit Basic auth do not collide',()=>{
 const item={url:'https://example.test/music',username:'사용자',auth:'password',transport:transport.options({legacy:true,basic:{enabled:true,sameCredentials:false,username:'proxy',password:'proxy-pass'},headers:[{name:'X-Gateway',value:'gate'}]})};
 const url=subsonic.requestURL(item,'p&雪','stream',{id:'1',p:'injected'});assert.equal(url.searchParams.get('p'),'enc:'+Buffer.from('p&雪').toString('hex'));assert.equal(url.searchParams.has('t'),false);
 const headers=transport.requestHeaders(item,'p&雪');assert.equal(headers.get('Authorization'),'Basic '+Buffer.from('proxy:proxy-pass').toString('base64'));assert.equal(headers.get('X-Gateway'),'gate');
 assert.equal(subsonic.requestURL({...item,auth:'apiKey'},'key','ping').searchParams.get('apiKey'),'key');
 for(const name of ['Host','Content-Length','Cookie','Range'])assert.throws(()=>transport.options({headers:[{name,value:'x'}]}));
 assert.throws(()=>transport.options({headers:[{name:'X-Token',value:'a\r\nb'}]}));
 assert.throws(()=>transport.options({headers:[{name:'X-A',value:'1'},{name:'x-a',value:'2'}]}));
});
test('saved transport uses vault, blank edit keeps credentials and failure preserves disk',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'core-auth-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const vault={isEncryptionAvailable:()=>true,encryptString:s=>Buffer.from(s).map(b=>b^71),decryptString:b=>Buffer.from(b).map(b=>b^71).toString()};
 const mock=t.mock.method(global,'fetch',async(url,init)=>{assert.equal(init.headers.get('X-Gateway'),'gateway-secret');return Response.json({'subsonic-response':{status:'ok'}})});
 const c=new Connections(dir,vault),saved=await c.save({kind:'subsonic',name:'N',url:'https://example.test',username:'user',token:'login-secret',advanced:{legacy:true,headers:[{name:'X-Gateway',value:'gateway-secret'}]}});c.select(saved.id);
 const disk=fs.readFileSync(c.file,'utf8');for(const secret of ['login-secret','gateway-secret'])assert.ok(!disk.includes(secret));assert.ok(!JSON.stringify(c.list(false)).includes('gateway-secret'));
 const restarted=new Connections(dir,vault);assert.equal(restarted.transport(saved.id).headers[0].value,'gateway-secret');assert.equal(restarted.credential(),'login-secret');
 await restarted.save({...restarted.configuration(saved.id),token:''});assert.equal(restarted.credential(),'login-secret');
 const before=fs.readFileSync(c.file,'utf8');mock.mock.mockImplementation(async()=>new Response(null,{status:401}));await assert.rejects(restarted.save({...restarted.configuration(saved.id),token:'bad'}));assert.equal(fs.readFileSync(c.file,'utf8'),before);
});
test('headers reach cover and ranged streaming, redirects and other origins are rejected',async t=>{
 let seen=0;const server=http.createServer((req,res)=>{seen++;assert.equal(req.headers['x-auth'],'token');assert.equal(req.headers.authorization,'Basic '+Buffer.from('u:p').toString('base64'));if(req.url==='/redirect'){res.writeHead(302,{Location:'http://127.0.0.1:1'}).end();return;}if(req.headers.range){res.writeHead(206,{'Content-Range':'bytes 0-2/3'});}res.end('abc');});
 await new Promise(r=>server.listen(0,'127.0.0.1',r));t.after(()=>server.close());const item={url:'http://127.0.0.1:'+server.address().port,username:'u',transport:transport.options({headers:[{name:'X-Auth',value:'token'}],basic:{enabled:true,sameCredentials:true}})};
 assert.equal(await (await transport.request(item,'p',item.url+'/cover')).text(),'abc');const ranged=await transport.request(item,'p',item.url+'/stream',{headers:{Range:'bytes=0-2'}});assert.equal(ranged.status,206);assert.equal(await ranged.text(),'abc');
 await assert.rejects(transport.request(item,'p',item.url+'/redirect'));assert.throws(()=>transport.request(item,'p','http://other.test/'));assert.equal(seen,3);
});
test('PKCS12 mutual TLS authenticates metadata and streaming without disabling server verification',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'core-mtls-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const openssl=process.env.OPENSSL||'openssl';
 const run=args=>execFileSync(openssl,args,{cwd:dir,stdio:'ignore'});
 fs.writeFileSync(path.join(dir,'openssl.cnf'),'[req]\ndistinguished_name=dn\n[dn]\n');
 run(['req','-config','openssl.cnf','-x509','-newkey','rsa:2048','-nodes','-keyout','key.pem','-out','cert.pem','-days','1','-subj','/CN=localhost','-addext','subjectAltName=DNS:localhost']);
 run(['pkcs12','-export','-inkey','key.pem','-in','cert.pem','-out','client.p12','-passout','pass:fixture']);
 const cert=fs.readFileSync(path.join(dir,'cert.pem'));const server=https.createServer({key:fs.readFileSync(path.join(dir,'key.pem')),cert,ca:cert,requestCert:true,rejectUnauthorized:true},(req,res)=>{assert.equal(req.socket.authorized,true);assert.equal(req.headers['x-auth'],'token');res.end('authenticated');});
 await new Promise(r=>server.listen(0,'127.0.0.1',r));t.after(()=>server.close());
 // Child trusts only this fixture CA in addition to normal Node roots. Production
 // adapter is unmodified and never sets rejectUnauthorized=false.
 const source=`const {request}=require(${JSON.stringify(path.resolve(__dirname,'../connection-http.cjs'))});const fs=require('node:fs');const item={url:'https://localhost:${server.address().port}',transport:{headers:[{name:'X-Auth',value:'token'}],certificate:{pfx:fs.readFileSync(${JSON.stringify(path.join(dir,'client.p12'))}).toString('base64'),password:'fixture'}}};(async()=>{for(const route of ['/ping','/stream'])if(await(await request(item,'',item.url+route)).text()!=='authenticated')throw Error('TLS body');})().catch(()=>{process.exitCode=1});`;
 const child=require('node:child_process').spawn(process.execPath,['-e',source],{env:{...process.env,NODE_EXTRA_CA_CERTS:path.join(dir,'cert.pem')},stdio:'pipe'});let output='';child.stderr.on('data',chunk=>output+=chunk);assert.equal(await new Promise(r=>child.on('exit',r)),0,output);
});
