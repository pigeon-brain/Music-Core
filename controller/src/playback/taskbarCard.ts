export type TaskbarCard = {title: string; artist: string; album: string; label: string; position: number; duration: number};
export function previewTime(value: number) {
  const seconds=Math.max(0,Math.floor(Number.isFinite(value)?value:0));
  return `${Math.floor(seconds/60)}:${String(seconds%60).padStart(2,'0')}`;
}
/** Render only on shell requests; the bitmap never becomes another player UI. */
export function drawTaskbarCard(canvas: HTMLCanvasElement, value: TaskbarCard, cover?: CanvasImageSource) {
  const context=canvas.getContext('2d');if(!context)return;
  context.setTransform(canvas.width/360,0,0,canvas.height/180,0,0);
  context.fillStyle='#faf9fe';context.fillRect(0,0,360,180);
  context.fillStyle='#ebe7f7';context.beginPath();context.roundRect(16,16,88,88,7);context.fill();
  if(cover){context.save();context.beginPath();context.roundRect(16,16,88,88,7);context.clip();context.drawImage(cover,16,16,88,88);context.restore();}
  else {context.strokeStyle='#9d8ed4';context.lineWidth=3;context.beginPath();context.arc(60,60,26,0,Math.PI*2);context.stroke();context.beginPath();context.arc(60,60,7,0,Math.PI*2);context.stroke();}
  const text=(content: string,x: number,y: number,width: number,font: string,color: string)=>{
    context.font=font;context.fillStyle=color;
    let label=content;
    if(context.measureText(label).width>width){while(label&&context.measureText(label+'…').width>width)label=label.slice(0,-1);label+='…';}
    context.fillText(label,x,y);
  };
  const family='"Segoe UI", "Malgun Gothic", sans-serif';
  text(value.title||'선택된 곡 없음',118,35,225,`600 17px ${family}`,'#25232c');
  text(value.artist,118,58,225,`13px ${family}`,'#65616f');
  text(value.album,118,80,225,`12px ${family}`,'#888292');
  text(value.label,118,103,225,`12px ${family}`,'#6d55cc');
  context.fillStyle='#e1dcea';context.beginPath();context.roundRect(16,126,328,4,2);context.fill();
  const progress=value.duration>0?Math.max(0,Math.min(1,value.position/value.duration)):0;
  if(progress){context.fillStyle='#7760d4';context.beginPath();context.roundRect(16,126,328*progress,4,2);context.fill();}
  text(previewTime(value.position),16,150,90,`12px ${family}`,'#777180');
  context.font=`12px ${family}`;const total=previewTime(value.duration);
  text(total,344-context.measureText(total).width,150,90,`12px ${family}`,'#777180');
  text('MUSIC CORE',16,171,250,`600 10px ${family}`,'#9a90b0');
}
export function rgbaToBgra(data: Uint8ClampedArray) {
  const pixels=new Uint8Array(data.length);
  for(let i=0;i<data.length;i+=4){pixels[i]=data[i+2];pixels[i+1]=data[i+1];pixels[i+2]=data[i];pixels[i+3]=data[i+3];}
  return pixels;
}
