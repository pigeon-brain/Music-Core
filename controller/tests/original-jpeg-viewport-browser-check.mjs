import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {readFile} from 'node:fs/promises';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const fixture=process.env.MUSIC_CORE_JPEG_FIXTURE;
if(!fixture)throw Error('Set MUSIC_CORE_JPEG_FIXTURE to a private local 8934×12853 baseline JPEG');
const original=await readFile(fixture);
const expected=createHash('sha256').update(original).digest('hex');
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),configFile:false,logLevel:'error',
  server:{host:'127.0.0.1',port:0,allowedHosts:['musiccore-jpeg-lan.invalid']},
  plugins:[{name:'original-jpeg-fixture',configureServer(vite){
    vite.middlewares.use((req,res,next)=>{
      if(req.url==='/fixture-original.jpg'){
        res.writeHead(200,{'Content-Type':'image/jpeg','Content-Length':original.length,'Cache-Control':'no-store'});
        res.end(original);
      }else if(req.url==='/fixture-jpeg-viewer'){
        res.setHeader('Content-Type','text/html');
        res.end('<!doctype html><title>synthetic decoder test</title><canvas></canvas>');
      }else next();
    });
  }}],
});
let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true,args:['--host-resolver-rules=MAP musiccore-jpeg-lan.invalid 127.0.0.1','--no-proxy-server']});
  const port=server.httpServer.address().port;
  for(const [viewportWidth,dpr,desired] of [[390,3,[1170,1684]],[1180,1,[1117,1607]]]){
    const page=await browser.newPage({viewport:{width:viewportWidth,height:800},deviceScaleFactor:dpr});
    await page.goto(`http://127.0.0.1:${port}/fixture-jpeg-viewer`);
    const result=await page.evaluate(async({viewportWidth,dpr})=>{
      const {decodeOriginalJPEGForViewport:decode}=await import('/src/playback/originalJPEGViewport.ts');
      const source=await (await fetch('/fixture-original.jpg')).blob();
      const Native=globalThis.ImageDecoder;
      let requested,closed=0;
      globalThis.ImageDecoder=class {
        static isTypeSupported(type){return Native.isTypeSupported(type);}
        constructor(init){requested=[init.desiredWidth,init.desiredHeight];this.native=new Native(init);}
        close(){closed++;this.native.close();}
        decode(...args){return this.native.decode(...args);}
      };
      const controller=new AbortController();
      const selected=await decode(source,{sourceWidth:8934,sourceHeight:12853,viewportWidth,viewportHeight:704,dpr},controller.signal);
      if(selected.kind!=='decoded')return selected;
      const {frame}=selected;
      const canvas=document.querySelector('canvas');
      const actual=[frame.displayWidth,frame.displayHeight];
      canvas.width=actual[0];canvas.height=actual[1];
      const context=canvas.getContext('2d');
      context.drawImage(frame,0,0);
      const rendered=context.getImageData(Math.floor(canvas.width/2),Math.floor(canvas.height/2),1,1).data[3]===255;
      const display=[selected.displayWidth,selected.displayHeight];
      controller.abort();
      const frameClosed=frame.codedWidth===0&&frame.codedHeight===0;
      selected.release();
      canvas.width=0;
      const digest=await crypto.subtle.digest('SHA-256',await source.arrayBuffer());
      return {kind:selected.kind,actual,display,rendered,frameClosed,closed,requested,
        sourceSHA:[...new Uint8Array(digest)].map(x=>x.toString(16).padStart(2,'0')).join('')};
    },{viewportWidth,dpr});
    assert.equal(result.kind,'decoded',JSON.stringify(result));
    assert.deepEqual(result.requested,desired);
    assert.deepEqual(result.actual,[1117,1607]);
    assert.equal(result.display[0]<=viewportWidth&&result.display[1]<=704,true);
    assert.equal(result.sourceSHA,expected);
    assert.equal(result.rendered,true);
    assert.equal(result.frameClosed,true);
    assert.equal(result.closed,1);
    await page.close();
  }
  const page=await browser.newPage();
  await page.goto(`http://musiccore-jpeg-lan.invalid:${port}/fixture-jpeg-viewer`);
  assert.deepEqual(await page.evaluate(async()=>{
    const {decodeOriginalJPEGForViewport:decode}=await import('/src/playback/originalJPEGViewport.ts');
    return decode(new Blob([],{type:'image/jpeg'}),{sourceWidth:8934,sourceHeight:12853,viewportWidth:390,viewportHeight:704,dpr:3});
  }),{kind:'unsupported',reason:'insecure_context'});
  await page.close();
  console.log('PASS original JPEG fit decoder renders unchanged source at 390/1180, releases frame, and reports LAN capability');
}finally{await browser?.close();await server.close();}
