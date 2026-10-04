const {parentPort}=require('node:worker_threads');
const {artistTagSource}=require('./artist-credits.cjs');
const parser=import('music-metadata');
parentPort.on('message',async({id,file,cover})=>{
 try{
  const {parseFile}=await parser;
  const value=await parseFile(file,{skipCovers:!cover,skipPostHeaders:true});
  const picture=value.common.picture?.[0];
  parentPort.postMessage({id,value:cover?(picture&&picture.data.byteLength<=(cover==='original'?32:16)*1024**2?{data:picture.data,mime:picture.format}:null):{common:value.common,format:value.format,artistTagSource:artistTagSource(value.native)}});
 }catch(error){parentPort.postMessage({id,error:error.message});}
});
