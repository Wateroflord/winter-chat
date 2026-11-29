import 'package:flutter_test/flutter_test.dart';
import 'package:winter_chat/screens/watch_screen.dart';

void main() {
  test('номер видео YouTube из разных ссылок', () {
    expect(youtubeId('https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s'), 'dQw4w9WgXcQ');
    expect(youtubeId('https://youtu.be/dQw4w9WgXcQ?si=abc'), 'dQw4w9WgXcQ');
    expect(youtubeId('https://m.youtube.com/watch?v=abc123'), 'abc123');
    expect(youtubeId('https://www.youtube.com/shorts/XyZ987'), 'XyZ987');
    expect(youtubeId('https://music.youtube.com/watch?v=qwe'), 'qwe');
    expect(youtubeId('https://example.com/video.mp4'), isNull);
    expect(youtubeId('не ссылка'), isNull);
  });
}
