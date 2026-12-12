const {execFile}=require('node:child_process');
const {createHash}=require('node:crypto');
const path=require('node:path');
const run=(file,args)=>new Promise((resolve,reject)=>execFile(file,args,{windowsHide:true,timeout:6000,maxBuffer:8*1024*1024,encoding:'utf8'},(error,out)=>error?reject(error):resolve(out)));
const unknown=message=>({route:'unknown',route_verified:false,route_status:message});
function linuxGainOutput(endpoint,name){
  if(typeof endpoint!=='string'||!endpoint||endpoint.length>512)return null;
  return {id:createHash('sha256').update('linux\n'+endpoint).digest('hex').slice(0,32),name};
}
function publicOutput(context){
  const {gain_output,...telemetry}=context;
  return telemetry;
}
function privateGainOutput(context){
  return context.route_verified===true?context.gain_output??null:null;
}
function pipewireContext(objects,pids) {
  if(!Array.isArray(objects))throw Error('Invalid PipeWire snapshot');
  const nodes=objects.filter(o=>o.type==='PipeWire:Interface:Node');
  const byId=new Map(objects.map(o=>[o.id,o]));
  const props=o=>o?.info?.props||{};
  const sinks=nodes.filter(o=>props(o)['media.class']==='Audio/Sink');
  const streams=nodes.filter(o=>props(o)['media.class']==='Stream/Output/Audio' && pids.includes(Number(props(o)['application.process.id'])));
  const links=objects.filter(o=>o.type==='PipeWire:Interface:Link' && ['active','paused'].includes(o.info?.state));
  const visited=new Set(streams.map(o=>o.id)),found=new Set();
  for(let i=0;i<64;i++) {
    let changed=false;
    for(const link of links) {
      const from=Number(link.info['output-node-id']),to=Number(link.info['input-node-id']);
      if(visited.has(from)&&!visited.has(to)){visited.add(to);changed=true;}
    }
    if(!changed)break;
  }
  sinks.filter(n=>visited.has(n.id)).forEach(n=>found.add(n));
  let node,verified=false;
  if(found.size===1){node=[...found][0];verified=true;}
  else if(found.size>1)return {platform:'linux',...unknown('복수 PipeWire 출력: 단일 경로 확인 불가')};
  else {
    const metadata=objects.find(o=>o.type==='PipeWire:Interface:Metadata' && o.props?.['metadata.name']==='default');
    const setting=metadata?.metadata?.find(m=>m.key==='default.audio.sink');
    try {const value=typeof setting?.value==='string'?JSON.parse(setting.value):setting?.value;node=sinks.find(n=>props(n)['node.name']===value?.name);}catch{}
  }
  if(!node)return {platform:'linux',...unknown('PipeWire 출력 장치를 찾지 못했습니다.')};
  const p={...props(byId.get(Number(props(node)['device.id']))),...props(node)};
  const format=node.info?.params?.Format?.[0];
  const route=p['device.api']==='bluez5'||p['api.bluez5.address']?'bluetooth':p['device.bus']==='usb'?'usb':'unknown';
  const result={platform:'linux',route,route_verified:verified,device_name:String(p['node.description']||p['node.nick']||'출력 장치').slice(0,160),
    route_status:verified?'Music Core의 PipeWire 연결':'PipeWire 기본 출력 · 앱의 재생 경로 확인 전'};
  if(verified)result.gain_output=linuxGainOutput(p['node.name'],result.device_name);
  if(format?.rate>=8000&&format.rate<=768000){result.os_sample_rate=format.rate;result.os_encoding=String(format.format||'PCM').slice(0,32);result.os_channels=format.channels;result.os_format_source='PipeWire 장치 협상 형식';}
  if(route==='bluetooth'&&p['api.bluez5.codec']){result.bluetooth_codec=String(p['api.bluez5.codec']).slice(0,64);result.bluetooth_status='PipeWire가 보고한 코덱 · 실제 링크 비트레이트 미측정';}
  return result;
}
function pulseContext(sinks,inputs,pids){
  if(!Array.isArray(sinks)||!Array.isArray(inputs))throw Error('Invalid PulseAudio snapshot');
  const matched=inputs.filter(item=>pids.includes(Number(item.properties?.['application.process.id'])));
  const ids=new Set(matched.map(item=>Number(item.sink)));
  if(ids.size!==1)return {platform:'linux',...unknown(ids.size?'복수 PulseAudio 출력: 단일 경로 확인 불가':'앱의 PulseAudio 출력 연결을 찾지 못했습니다.')};
  const sink=sinks.find(item=>Number(item.index)===[...ids][0]);
  if(!sink)return {platform:'linux',...unknown('PulseAudio 출력 장치를 찾지 못했습니다.')};
  const p=sink.properties||{},route=p['device.api']==='bluez5'||p['device.bus']==='bluetooth'||p['api.bluez5.address']?'bluetooth':p['device.bus']==='usb'?'usb':'unknown';
  const result={platform:'linux',route,route_verified:true,device_name:String(sink.description||'출력 장치').slice(0,160),route_status:'Music Core의 PulseAudio 연결'};
  result.gain_output=linuxGainOutput(sink.name,result.device_name);
  const format=typeof sink.sample_specification==='string'?sink.sample_specification.match(/^(\S+)\s+(\d+)ch\s+(\d+)Hz$/):null;
  if(format&&Number(format[3])>=8000&&Number(format[3])<=768000){result.os_encoding=format[1];result.os_channels=Number(format[2]);result.os_sample_rate=Number(format[3]);result.os_format_source='PulseAudio 출력 장치 형식';}
  return result;
}
async function probe(platform,pids) {
  if(platform==='win32')return JSON.parse(await run(path.join(__dirname,'native','OutputProbe.exe'),[pids.join(',')]));
  if(platform==='linux'){
    try{return pipewireContext(JSON.parse(await run('pw-dump',[])),pids);}
    catch{
      const [sinks,inputs]=await Promise.all([run('pactl',['-f','json','list','sinks']),run('pactl',['-f','json','list','sink-inputs'])]);
      return pulseContext(JSON.parse(sinks),JSON.parse(inputs),pids);
    }
  }
  return unknown('지원하지 않는 데스크톱 OS');
}
module.exports={probe,pipewireContext,pulseContext,unknown,publicOutput,privateGainOutput};
