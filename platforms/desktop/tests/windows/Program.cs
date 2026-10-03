using System.Text.Json;
var cases = new[] {
    (new WindowsSession(4,2), new[]{OutputStatus.NotFound}, "Windows 세션 연결 끊김"),
    (new WindowsSession(0,2), new[]{OutputStatus.NotFound}, "원격 세션에 오디오 출력 없음"),
    (new WindowsSession(0,0), new[]{OutputStatus.NotFound}, "기본 오디오 출력이 없습니다"),
    (new WindowsSession(4,2), new[]{unchecked((int)0x80070005)}, "권한 거부"),
    (new WindowsSession(0,0), new[]{unchecked((int)0x88890004)}, "0x88890004"),
    (new WindowsSession(null,null), Array.Empty<int>(), "기본 오디오 출력이 없습니다"),
};
foreach (var (session,errors,expected) in cases)
    if(!OutputStatus.Missing(session,errors).Contains(expected))throw new Exception(expected);
Console.WriteLine(JsonSerializer.Serialize(new {passed=cases.Length}));
