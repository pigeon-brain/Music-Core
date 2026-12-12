const {test}=require('node:test');
const assert=require('node:assert/strict');
const {pipewireContext,pulseContext,publicOutput,privateGainOutput}=require('../outputs.cjs');
const node=(id,props,format)=>({id,type:'PipeWire:Interface:Node',info:{props,params:{Format:format?[format]:[]}}});
const sink=node(20,{'media.class':'Audio/Sink','node.name':'usb','device.id':5,'node.description':'Test DAC'},{format:'S24LE',rate:48000,channels:2});
const stream=node(40,{'media.class':'Stream/Output/Audio','application.process.id':'123'});
const device={id:5,type:'PipeWire:Interface:Device',info:{props:{'device.bus':'usb'}}};
const link=(from,to)=>({type:'PipeWire:Interface:Link',info:{state:'active','output-node-id':from,'input-node-id':to}});
test('actual process route wins over an unrelated default and graph rate',()=>{
  const result=pipewireContext([device,sink,stream,link(40,50),link(50,20),{type:'PipeWire:Interface:Metadata',props:{'metadata.name':'default'},metadata:[{key:'default.audio.sink',value:'{"name":"other"}'}]}],[123]);
  assert.equal(result.route_verified,true);assert.equal(result.route,'usb');assert.equal(result.os_sample_rate,48000);assert.equal(result.os_encoding,'S24LE');assert.equal(result.max_sample_rate,undefined);
});
test('default without this app route is unverified; unrelated app cannot impose its output',()=>{
  const metadata={type:'PipeWire:Interface:Metadata',props:{'metadata.name':'default'},metadata:[{key:'default.audio.sink',value:{name:'usb'}}]};
  const value=pipewireContext([sink,stream,link(40,20),metadata],[456]);
  assert.equal(value.route_verified,false);assert.equal(value.device_name,'Test DAC');
});
test('multiple outputs are unknown; Bluetooth codec does not invent a kbps maximum',()=>{
  const bt=node(21,{'media.class':'Audio/Sink','device.api':'bluez5','api.bluez5.codec':'ldac'});
  assert.equal(pipewireContext([sink,bt,stream,link(40,20),link(40,21)],[123]).route_verified,false);
  const value=pipewireContext([bt,stream,link(40,21)],[123]);
  assert.equal(value.bluetooth_codec,'ldac');assert.equal(value.max_stream_kbps,undefined);assert.equal(value.os_sample_rate,undefined);
});
test('PulseAudio follows this application rather than another client',()=>{
  const sinks=[{index:1,name:'speaker',description:'USB DAC',properties:{'device.bus':'usb'},sample_specification:'s24le 2ch 96000Hz'},{index:2,name:'other'}];
  const value=pulseContext(sinks,[{sink:2,properties:{'application.process.id':'999'}},{sink:1,properties:{'application.process.id':'123'}}],[123]);
  assert.equal(value.device_name,'USB DAC');assert.equal(value.route_verified,true);assert.equal(value.route,'usb');assert.equal(value.os_sample_rate,96000);
  assert.equal(pulseContext(sinks,[{sink:2,properties:{'application.process.id':'999'}}],[123]).route_verified,false);
});
test('PulseAudio duplicate streams to one sink are supported; multiple sinks stay unverified',()=>{
  const sinks=[{index:1,name:'speaker',properties:{}},{index:2,name:'headphones',properties:{}}];
  const input=sink=>({sink,properties:{'application.process.id':'123'}});
  assert.equal(pulseContext(sinks,[input(1),input(1)],[123]).route_verified,true);
  assert.equal(pulseContext(sinks,[input(1),input(2)],[123]).route_verified,false);
});
test('verified local profiles distinguish equal labels and never appear in Core telemetry',()=>{
  const a=node(20,{'media.class':'Audio/Sink','node.name':'synthetic.endpoint.a','node.description':'Same name'});
  const b=node(21,{'media.class':'Audio/Sink','node.name':'synthetic.endpoint.b','node.description':'Same name'});
  const first=pipewireContext([a,b,stream,link(40,20)],[123]);
  const second=pipewireContext([a,b,stream,link(40,21)],[123]);
  const firstProfile=privateGainOutput(first),secondProfile=privateGainOutput(second);
  assert.match(firstProfile.id,/^[a-f0-9]{32}$/);
  assert.notEqual(firstProfile.id,secondProfile.id);
  assert.equal(firstProfile.name,secondProfile.name);
  const pulse=pulseContext([{index:1,name:'synthetic.endpoint.a',description:'Same name'}],[{sink:1,properties:{'application.process.id':'123'}}],[123]);
  assert.deepEqual(privateGainOutput(pulse),firstProfile);
  assert.equal(privateGainOutput({...first,route_verified:false}),null);
  assert.equal(privateGainOutput(pipewireContext([a,b,stream,link(40,20),link(40,21)],[123])),null);
  const telemetry=JSON.stringify(publicOutput(first));
  assert.ok(!telemetry.includes(firstProfile.id));
  assert.ok(!telemetry.includes('gain_output'));
  assert.ok(!telemetry.includes('synthetic.endpoint.a'));
});
