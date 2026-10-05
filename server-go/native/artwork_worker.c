/* Framed native artwork candidate, explicitly owned by the Go renderer.
 * Uses FFmpeg public APIs; no media path, URL, credentials or disk cache.
 * Build: cc -O2 -Wall -Wextra artwork_worker.c -o artwork-worker
 *        $(pkg-config --cflags --libs libavcodec libavutil libswscale)
 * FFmpeg 7.1 ABI; decoder and encoder contexts are freed for every request.
 */
#include <stdint.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <libavcodec/avcodec.h>
#include <libavutil/imgutils.h>
#include <libavutil/opt.h>
#include <libswscale/swscale.h>

#define SOURCE_LIMIT (32U << 20)
#define OUTPUT_LIMIT (8U << 20)
#define PIXEL_LIMIT 20000000

static uint32_t read_be(const uint8_t *p) {
    return ((uint32_t)p[0]<<24)|((uint32_t)p[1]<<16)|((uint32_t)p[2]<<8)|p[3];
}
static int exact(void *buffer, size_t length) {
    uint8_t *p = buffer;
    while (length) {
        size_t count = fread(p, 1, length, stdin);
        if (!count) return -1;
        p += count; length -= count;
    }
    return 0;
}
static int reply(uint32_t status, const uint8_t *data, uint32_t length) {
    uint8_t header[8];
    for (int i=0;i<4;i++) {header[i]=(uint8_t)(status>>(24-i*8)); header[i+4]=(uint8_t)(length>>(24-i*8));}
    return fwrite(header,1,8,stdout)!=8 || (length && fwrite(data,1,length,stdout)!=length) || fflush(stdout);
}
static int limited_buffer(AVCodecContext *ctx, AVFrame *frame, int flags) {
    if (frame->width<=0 || frame->height<=0 || frame->width>(PIXEL_LIMIT/frame->height)) return AVERROR_INVALIDDATA;
    return avcodec_default_get_buffer2(ctx, frame, flags);
}
static AVFrame *bgra_frame(int w, int h) {
    if (w<=0 || h<=0 || w>PIXEL_LIMIT/h) return NULL;
    AVFrame *f=av_frame_alloc();
    if (!f) return NULL;
    f->format=AV_PIX_FMT_BGRA; f->width=w; f->height=h;
    if (av_frame_get_buffer(f,32)<0) av_frame_free(&f);
    return f;
}
static AVFrame *scale_frame(AVFrame *input, int w, int h) {
    AVFrame *out=bgra_frame(w,h);
    if (!out) return NULL;
    struct SwsContext *s=sws_getContext(input->width,input->height,input->format,w,h,AV_PIX_FMT_BGRA,SWS_LANCZOS,NULL,NULL,NULL);
    if (!s) {av_frame_free(&out);return NULL;}
    const int *coeff=sws_getCoefficients(input->colorspace==AVCOL_SPC_BT709?SWS_CS_ITU709:SWS_CS_DEFAULT);
    sws_setColorspaceDetails(s,coeff,input->color_range==AVCOL_RANGE_JPEG,coeff,1,0,1<<16,1<<16);
    int lines=sws_scale(s,(const uint8_t *const*)input->data,input->linesize,0,input->height,out->data,out->linesize);
    sws_freeContext(s);
    if (lines!=h) av_frame_free(&out);
    return out;
}
static AVFrame *canvas_frame(AVFrame *input, uint32_t *v) {
    AVFrame *pixels=scale_frame(input,input->width,input->height),*out=bgra_frame(v[8],v[9]);
    if (!pixels || !out || v[10]>(uint32_t)out->width || v[11]>(uint32_t)out->height || input->width>out->width-(int)v[10] || input->height>out->height-(int)v[11]) {
        av_frame_free(&pixels);av_frame_free(&out);return NULL;
    }
    for (int y=0;y<out->height;y++) for (int x=0;x<out->width;x++) {
        uint8_t *p=out->data[0]+y*out->linesize[0]+x*4;
        p[0]=p[1]=p[2]=0; p[3]=v[12]?0:255;
    }
    for (int y=0;y<input->height;y++) memcpy(out->data[0]+(y+v[11])*out->linesize[0]+v[10]*4,pixels->data[0]+y*pixels->linesize[0],input->width*4);
    av_frame_free(&pixels);return out;
}
static AVFrame *orient_frame(AVFrame *input, int o) {
    if (o==1) return av_frame_clone(input);
    int w=input->width,h=input->height;
    AVFrame *out=bgra_frame(o>=5?h:w,o>=5?w:h);
    if (!out) return NULL;
    for (int y=0;y<out->height;y++) for (int x=0;x<out->width;x++) {
        int sx=x,sy=y;
        switch(o) {
            case 2:sx=w-1-x;break; case 3:sx=w-1-x;sy=h-1-y;break;case 4:sy=h-1-y;break;
            case 5:sx=y;sy=x;break;case 6:sx=y;sy=h-1-x;break;
            case 7:sx=w-1-y;sy=h-1-x;break;case 8:sx=w-1-y;sy=x;break;
        }
        memcpy(out->data[0]+y*out->linesize[0]+x*4,input->data[0]+sy*input->linesize[0]+sx*4,4);
    }
    return out;
}
static int convert(uint32_t *v, const uint8_t *data) {
    enum AVCodecID id=v[3]==1?AV_CODEC_ID_MJPEG:v[3]==2?AV_CODEC_ID_PNG:AV_CODEC_ID_WEBP;
    const AVCodec *decoder=avcodec_find_decoder(id),*encoder=avcodec_find_encoder_by_name("libwebp");
    AVCodecContext *dc=NULL,*ec=NULL;
    AVFrame *decoded=NULL,*canvas=NULL,*scaled=NULL,*oriented=NULL;
    AVPacket *source=NULL,*result=NULL;
    uint32_t status=3; /* Infrastructure/encoder failure must not become None. */
    int replied=0;
    if (!decoder || !encoder) return -1;
    dc=avcodec_alloc_context3(decoder); decoded=av_frame_alloc(); source=av_packet_alloc();result=av_packet_alloc();
    if (!dc || !decoded || !source || !result) goto done;
    dc->thread_count=1;dc->lowres=v[4];dc->get_buffer2=limited_buffer;
    /* FFmpeg checks an aligned width before get_buffer2. Its independent
     * AV_PIX_FMT_NONE size check already requires (8*w+1024)*(h+128)<INT_MAX.
     * Match that allocation ceiling, not the exact logical pixel limit:
     * 5001x3999 is below 20MP but 5008x3999 alignment is slightly above it.
     * Go checks coded dimensions; limited_buffer checks actual decoded pixels.
     */
    dc->max_pixels=(int64_t)INT_MAX/8;
    int open_error=avcodec_open2(dc,decoder,NULL);
    if (open_error<0) {if (open_error!=AVERROR(ENOMEM) && id==AV_CODEC_ID_MJPEG && v[4])status=2;goto done;}
    if (av_new_packet(source,v[2])<0) goto done;
    memcpy(source->data,data,v[2]);
    int decode_error=avcodec_send_packet(dc,source);
    if (decode_error>=0)decode_error=avcodec_receive_frame(dc,decoded);
    if (decode_error<0) {
        if (decode_error!=AVERROR(ENOMEM))status=(id==AV_CODEC_ID_MJPEG && v[4])?2:0;
        goto done;
    }
    if (v[8]) {canvas=canvas_frame(decoded,v);if (!canvas)goto done;}
    scaled=scale_frame(canvas?canvas:decoded,v[5],v[6]);
    if (!scaled) goto done;
    oriented=orient_frame(scaled,v[7]);if (!oriented)goto done;
    ec=avcodec_alloc_context3(encoder);if (!ec)goto done;
    ec->width=oriented->width;ec->height=oriented->height;ec->pix_fmt=AV_PIX_FMT_BGRA;ec->time_base=(AVRational){1,1};ec->thread_count=1;ec->compression_level=3;
    if (av_opt_set_double(ec->priv_data,"quality",82,0)<0 || avcodec_open2(ec,encoder,NULL)<0)goto done;
    oriented->pts=0;
    if (avcodec_send_frame(ec,oriented)<0 || avcodec_receive_packet(ec,result)<0)goto done;
    if (result->size<=0 || (uint32_t)result->size>OUTPUT_LIMIT)goto done;
    replied=1;status=1;
    if (reply(status,result->data,result->size))status=3;
done:
    if (!replied && reply(status,NULL,0))status=3;
    av_packet_free(&source);av_packet_free(&result);
    av_frame_free(&decoded);av_frame_free(&canvas);av_frame_free(&scaled);av_frame_free(&oriented);
    avcodec_free_context(&dc);avcodec_free_context(&ec);
    return status==3?-1:0;
}
int main(void) {
    av_log_set_level(AV_LOG_QUIET);
    av_max_alloc(512U<<20);
    for (;;) {
        uint8_t header[52];uint32_t v[13];
        if (exact(header,sizeof(header)))return 0;
        for (int i=0;i<13;i++)v[i]=read_be(header+i*4);
        if (v[0]!=0x4d434152 || v[1]!=1 || !v[2] || v[2]>SOURCE_LIMIT || v[3]<1 || v[3]>3 || v[4]>3 || !v[5] || v[5]>960 || !v[6] || v[6]>960 || v[7]<1 || v[7]>8 || v[8]>PIXEL_LIMIT || v[9]>PIXEL_LIMIT || (!!v[8])!=(!!v[9]) || (v[8] && v[8]>PIXEL_LIMIT/v[9]) || v[12]>1)return 2;
        uint8_t *data=av_malloc(v[2]);if (!data)return 3;
        if (exact(data,v[2])) {av_free(data);return 2;}
        int error=convert(v,data);av_free(data);if (error)return 3;
    }
}
