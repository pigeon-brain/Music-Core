package org.musiccore.android

import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URI
import java.security.MessageDigest

/** Resume only an identical Core revision; partial or corrupt bytes are never playable. */
object VerifiedDownload {
    suspend fun fetch(store:OfflineStore,track:JSONObject,checkAllowed:()->Unit={},credential:String=CoreApi.token,
                      open:(URI)->HttpURLConnection={it.toURL().openConnection() as HttpURLConnection}) {
        checkAllowed()
        val hash=track.getString("sha256"); val size=track.getLong("bytes")
        require(size>0 && size<=store.maxBytes) {"파일이 기기 저장 한도보다 큽니다."}
        val destination=store.file(hash)
        val partial=File(store.directory,"$hash.part")
        if(destination.isFile && destination.length()==size && digest(destination)==hash) {store.remember(track);return}
        if(destination.exists()) destination.delete()
        if(partial.length()>size) partial.delete()
        val offset=partial.length()
        store.trim((size-offset).coerceAtLeast(0), setOf(hash))
        require(store.directory.usableSpace > size-offset+64L*1024*1024) {"휴대폰 저장 공간이 부족합니다."}
        val path=track.getString("content_url")
        require(Regex("^/api/offline/assets/[a-f0-9-]{36}/content\\?revision=[0-9a-f]{64}$").matches(path))
        if(offset<size) {
            val connection=open(URI(store.origin+path))
            try {
                connection.instanceFollowRedirects=false;connection.connectTimeout=10000;connection.readTimeout=10000
                if(credential.isNotBlank()) connection.setRequestProperty("Authorization","Bearer $credential")
                if(offset>0) connection.setRequestProperty("Range","bytes=$offset-")
                val status=connection.responseCode
                if(status !in listOf(200,206)) throw CoreApi.Failure(status,"원본 다운로드 실패 ($status)")
                require(connection.getHeaderField("X-Content-SHA256")==hash) {"원본 버전을 확인할 수 없습니다."}
                val append=status==206
                if(append) require(connection.getHeaderField("Content-Range")=="bytes $offset-${size-1}/$size") {"부분 다운로드 범위가 다릅니다."}
                var written=if(append) offset else 0L
                connection.inputStream.use {input->FileOutputStream(partial,append).use {out->
                    val buffer=ByteArray(65536)
                    while(true) {
                        currentCoroutineContext().ensureActive()
                        checkAllowed()
                        val count=input.read(buffer); if(count<0) break
                        written+=count;require(written<=size) {"원본 크기가 다릅니다."}
                        out.write(buffer,0,count)
                    }
                    out.fd.sync()
                }}
            } finally {connection.disconnect()}
        }
        if(partial.length()!=size) throw java.io.EOFException("다운로드가 끝나지 않았습니다. 다시 연결하면 이어받습니다.")
        if(digest(partial)!=hash) {partial.delete();error("원본 해시가 일치하지 않아 파일을 폐기했습니다.")}
        require(partial.renameTo(destination)) {"다운로드 파일을 저장하지 못했습니다."}
        store.remember(track)
    }
    internal suspend fun digest(file:File):String {
        val digest=MessageDigest.getInstance("SHA-256")
        file.inputStream().use {input->val buffer=ByteArray(65536);while(true) {currentCoroutineContext().ensureActive();val count=input.read(buffer);if(count<0) break;digest.update(buffer,0,count)}}
        return digest.digest().joinToString("") {"%02x".format(it.toInt() and 255)}
    }
}
