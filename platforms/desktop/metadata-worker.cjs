const {parentPort}=require('node:worker_threads');
const {artistTagSource}=require('./artist-credits.cjs');
const parser=import('music-metadata');
function r128Gain(comments,key){
 const tags=comments.filter(tag=>tag.id.toLowerCase()===key);
 const value=tags[0]?.value;
 if(tags.length!==1||typeof value!=='string'||value.length>6||value!==value.trim()||!/^[+-]?[0-9]+$/.test(value))return undefined;
 const gain=Number(value);
 return gain>=-32768&&gain<=32767?gain:undefined;
}
parentPort.on('message',async({id,file,cover})=>{
 try{
  const {parseFile}=await parser;
  const value=await parseFile(file,{skipCovers:!cover,skipPostHeaders:true});
  const picture=value.common.picture?.[0];
  const comments=value.native.vorbis||[];
  parentPort.postMessage({id,value:cover?(picture&&picture.data.byteLength<=(cover==='original'?32:16)*1024**2?{data:picture.data,mime:picture.format}:null):{
   common:value.common,format:value.format,artistTagSource:artistTagSource(value.native,value.common),
   r128TrackGain:r128Gain(comments,'r128_track_gain'),r128AlbumGain:r128Gain(comments,'r128_album_gain')}});
 }catch(error){parentPort.postMessage({id,error:error.message});}
});
