import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:http/http.dart' as http;
import 'package:media_kit/media_kit.dart';
import 'package:media_kit_video/media_kit_video.dart';
import 'package:path_provider/path_provider.dart';
import 'package:pocketbase/pocketbase.dart';

import '../api.dart';
import '../theme.dart';
import '../util.dart';
import 'chat_screen.dart' show askText, confirm, openUrl;

/// «Смотреть вместе»: видео и музыка играют у всех в чате одновременно.
/// Кто угодно в чате ставит паузу, перематывает или включает другое — у остальных плеер подстраивается.
class WatchScreen extends StatefulWidget {
  const WatchScreen({super.key, required this.chatId, required this.title});
  final String chatId;
  final String title;

  @override
  State<WatchScreen> createState() => _WatchScreenState();
}

const _videoExt = ['mp4', 'mkv', 'webm', 'mov', 'avi', 'm4v', 'ts'];
const _audioExt = ['mp3', 'm4a', 'ogg', 'opus', 'wav', 'flac', 'aac'];

String _ext(String name) {
  final i = name.lastIndexOf('.');
  return i < 0 ? '' : name.substring(i + 1).toLowerCase();
}

bool _isMedia(String name) => _videoExt.contains(_ext(name)) || _audioExt.contains(_ext(name));

/// Номер видео YouTube из ссылки (youtu.be/…, watch?v=…, shorts/…, live/…). null — не YouTube.
String? youtubeId(String url) {
  final u = Uri.tryParse(url.trim());
  if (u == null) return null;
  final host = u.host.toLowerCase().replaceFirst('www.', '').replaceFirst('m.', '');
  if (host == 'youtu.be') return u.pathSegments.isEmpty ? null : u.pathSegments.first;
  if (host != 'youtube.com' && host != 'music.youtube.com') return null;
  final v = u.queryParameters['v'];
  if (v != null && v.isNotEmpty) return v;
  final s = u.pathSegments;
  if (s.length >= 2 && (s[0] == 'shorts' || s[0] == 'live' || s[0] == 'embed')) return s[1];
  return null;
}

String _clock(Duration d) {
  final s = d.inSeconds;
  final h = s ~/ 3600, m = (s % 3600) ~/ 60, sec = s % 60;
  return h > 0 ? '$h:${two(m)}:${two(sec)}' : '$m:${two(sec)}';
}

class _WatchScreenState extends State<WatchScreen> {
  PocketBase get _pb => Api.I.pb;

  RecordModel? room;
  bool loading = true, busy = false;
  String? error, mediaError, status;
  UnsubscribeFunc? _unsub;

  late final Player player = Player();
  late final VideoController controller = VideoController(player);
  final _subs = <StreamSubscription<dynamic>>[];
  String _loadedKey = '';
  bool _ready = false, _audioOnly = false;
  double? _dragging; // секунды, пока тянем ползунок

  /// Наши часы минус часы сервера (мс).
  int _offset = 0;
  Timer? _timer;

  bool get _desktop => Platform.isWindows || Platform.isLinux;

  @override
  void initState() {
    super.initState();
    _subs.add(player.stream.duration.listen((d) {
      if (d > Duration.zero && !_ready) {
        _ready = true;
        _sync(force: true);
      }
      if (mounted) setState(() {});
    }));
    _subs.add(player.stream.width.listen((w) {
      if (mounted) setState(() => _audioOnly = (w ?? 0) == 0);
    }));
    _subs.add(player.stream.error.listen((e) {
      if (e.isNotEmpty && !_ready && mounted) setState(() => mediaError = 'Не получилось воспроизвести: $e');
    }));
    _timer = Timer.periodic(const Duration(seconds: 1), (t) {
      if (!mounted) return;
      if (t.tick % 2 == 0) _sync();
      setState(() {});
    });
    _start();
  }

  @override
  void dispose() {
    _timer?.cancel();
    for (final s in _subs) {
      unawaited(s.cancel());
    }
    final u = _unsub;
    if (u != null) unawaited(u().catchError((_) {}));
    unawaited(player.dispose());
    super.dispose();
  }

  Future<void> _start() async {
    await _measureClock();
    await _load();
    try {
      _unsub = await _pb.collection('watch_rooms').subscribe('*', (e) {
        final r = e.record;
        if (r == null || r.getStringValue('chat') != widget.chatId) return;
        if (e.action == 'delete') {
          _clear();
          return;
        }
        _apply(r);
      });
    } catch (_) {}
  }

  /// Разница часов: спрашиваем сервер и делим время запроса пополам.
  Future<void> _measureClock() async {
    var best = 1 << 30;
    for (var i = 0; i < 3; i++) {
      try {
        final t0 = DateTime.now().millisecondsSinceEpoch;
        final res = await _pb.send('/api/wc/time');
        final t1 = DateTime.now().millisecondsSinceEpoch;
        final server = (res as Map)['now'] as num;
        if (t1 - t0 < best) {
          best = t1 - t0;
          _offset = ((t0 + t1) ~/ 2) - server.toInt();
        }
      } catch (_) {}
    }
  }

  Future<void> _load() async {
    try {
      final list = await _pb.collection('watch_rooms').getList(perPage: 1, filter: 'chat = "${widget.chatId}"');
      error = null;
      if (list.items.isNotEmpty) await _apply(list.items.first);
    } on ClientException catch (e) {
      error = e.statusCode == 404 ? 'На сервере нет «Смотреть вместе» — обнови Winter Chat Server через Winter Hub.' : Api.errorText(e);
    } catch (e) {
      error = Api.errorText(e);
    }
    if (mounted) setState(() => loading = false);
  }

  void _clear() {
    room = null;
    _loadedKey = '';
    _ready = false;
    unawaited(player.stop());
    if (mounted) setState(() {});
  }

  /// Где сейчас должно быть видео у всех (секунды).
  double get _target {
    final r = room;
    if (r == null) return 0;
    final pos = r.getDoubleValue('pos');
    if (!r.getBoolValue('playing')) return pos;
    final serverNow = DateTime.now().millisecondsSinceEpoch - _offset;
    return pos + (serverNow - r.getIntValue('at')) / 1000;
  }

  Future<void> _apply(RecordModel r) async {
    room = r;
    final key = '${r.getStringValue('kind')}|${jsonEncode(r.data['src'])}';
    if (key != _loadedKey) {
      _loadedKey = key;
      await _open(r);
    } else {
      _sync(force: true);
    }
    if (mounted) setState(() {});
  }

  Future<void> _open(RecordModel r) async {
    _ready = false;
    mediaError = null;
    _audioOnly = false;
    await player.stop();
    final kind = r.getStringValue('kind');
    final src = Map<String, dynamic>.from(r.data['src'] as Map? ?? const {});
    try {
      switch (kind) {
        case 'file':
          final rec = await _pb.collection('${src['c']}').getOne('${src['r']}');
          final url = Api.I.fileUrl(rec, '${src['f']}').toString();
          await player.open(Media(url), play: false);
        case 'link':
          await player.open(Media('${src['url']}'), play: false);
        case 'youtube':
          if (!_desktop) {
            if (mounted) setState(() => mediaError = 'phone-youtube');
            return;
          }
          final urls = await _Ytdlp.resolve('${src['url']}', (s) {
            if (mounted) setState(() => status = s);
          });
          if (mounted) setState(() => status = null);
          await player.open(Media(urls.first), play: false);
          if (urls.length > 1) await player.setAudioTrack(AudioTrack.uri(urls[1]));
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          status = null;
          mediaError = 'Не получилось открыть: $e';
        });
      }
    }
  }

  /// Подстроить свой плеер под общее состояние.
  void _sync({bool force = false}) {
    final r = room;
    if (r == null || !_ready || _dragging != null) return;
    final want = r.getBoolValue('playing');
    final dur = player.state.duration.inMilliseconds / 1000;
    var t = _target;
    if (dur > 0 && t >= dur) {
      t = dur;
      if (player.state.playing) unawaited(player.pause());
      return;
    }
    final have = player.state.position.inMilliseconds / 1000;
    if (force || (have - t).abs() > 1.5) unawaited(player.seek(Duration(milliseconds: (t * 1000).round())));
    if (want && !player.state.playing) unawaited(player.play());
    if (!want && player.state.playing) unawaited(player.pause());
  }

  Future<void> _send(Map<String, dynamic> body) async {
    setState(() => busy = true);
    try {
      await _pb.send('/api/wc/watch/set', method: 'POST', body: {'chat': widget.chatId, ...body});
    } on ClientException catch (e) {
      if (mounted) toast(context, e.statusCode == 404 ? 'Обнови Winter Chat Server через Winter Hub.' : Api.errorText(e));
    } catch (e) {
      if (mounted) toast(context, Api.errorText(e));
    }
    if (mounted) setState(() => busy = false);
  }

  void _playPause() {
    final r = room;
    if (r == null) return;
    HapticFeedback.selectionClick();
    final pos = _ready ? player.state.position.inMilliseconds / 1000 : _target;
    unawaited(_send({'playing': !r.getBoolValue('playing'), 'pos': pos}));
  }

  void _seekTo(double sec) {
    final r = room;
    if (r == null) return;
    unawaited(player.seek(Duration(milliseconds: (sec * 1000).round())));
    unawaited(_send({'pos': sec, 'playing': r.getBoolValue('playing')}));
  }

  // ───────────── выбор, что смотреть ─────────────

  Future<void> _choose() async {
    final what = await showModalBottomSheet<String>(
      context: context,
      builder: (c) => SafeArea(
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          ListTile(
            leading: const Icon(Icons.link),
            title: const Text('Ссылка: YouTube или прямая на видео/музыку'),
            subtitle: Text(_desktop ? 'YouTube играет прямо тут' : 'YouTube на телефоне откроется в приложении YouTube', style: W.small),
            onTap: () => Navigator.pop(c, 'link'),
          ),
          ListTile(
            leading: const Icon(Icons.video_library_outlined),
            title: const Text('Видео или музыка из этого чата'),
            onTap: () => Navigator.pop(c, 'chat'),
          ),
          ListTile(
            leading: const Icon(Icons.cloud_outlined),
            title: const Text('Из Winter Cloud'),
            onTap: () => Navigator.pop(c, 'cloud'),
          ),
        ]),
      ),
    );
    if (!mounted || what == null) return;
    switch (what) {
      case 'link':
        final clip = await Clipboard.getData('text/plain');
        if (!mounted) return;
        final initial = (clip?.text ?? '').trim().startsWith('http') ? clip!.text!.trim() : '';
        final url = (await askText(context, 'Ссылка на видео', initial: initial))?.trim() ?? '';
        if (url.isEmpty) return;
        if (!url.startsWith('http')) {
          if (mounted) toast(context, 'Нужна ссылка, начинающаяся с http');
          return;
        }
        final yt = youtubeId(url);
        if (yt != null) {
          await _send({'kind': 'youtube', 'src': {'url': url, 'id': yt}, 'title': await _ytTitle(url)});
        } else {
          final name = Uri.tryParse(url)?.pathSegments.lastOrNull ?? 'Видео';
          await _send({'kind': 'link', 'src': {'url': url}, 'title': Uri.decodeComponent(name)});
        }
      case 'chat':
        await _pickFromChat();
      case 'cloud':
        await _pickFromCloud();
    }
  }

  /// Название ролика — через бесплатный oEmbed YouTube (без ключей).
  Future<String> _ytTitle(String url) async {
    try {
      final r = await http
          .get(Uri.https('www.youtube.com', '/oembed', {'url': url, 'format': 'json'}))
          .timeout(const Duration(seconds: 6));
      if (r.statusCode == 200) return '${(jsonDecode(utf8.decode(r.bodyBytes)) as Map)['title']}';
    } catch (_) {}
    return 'YouTube';
  }

  Future<void> _pickFromChat() async {
    List<RecordModel> msgs = [];
    try {
      final res = await _pb.collection('messages').getList(perPage: 200, sort: '-created', filter: 'chat = "${widget.chatId}" && files != "[]"');
      msgs = res.items;
    } catch (e) {
      if (mounted) toast(context, Api.errorText(e));
      return;
    }
    final items = [
      for (final m in msgs)
        for (final f in m.getListValue<String>('files'))
          if (_isMedia(f)) (m, f),
    ];
    if (!mounted) return;
    if (items.isEmpty) {
      toast(context, 'В этом чате пока нет видео и музыки. Отправь файл в чат или выбери ссылку.');
      return;
    }
    final picked = await _pickList(items.map((e) => (prettyFileName(e.$2), Api.I.nameOf(e.$1.getStringValue('author')))).toList());
    if (picked == null) return;
    final (m, f) = items[picked];
    await _send({'kind': 'file', 'src': {'c': 'messages', 'r': m.id, 'f': f}, 'title': prettyFileName(f)});
  }

  Future<void> _pickFromCloud() async {
    List<RecordModel> files = [];
    try {
      files = (await _pb.collection('cloud_files').getList(perPage: 300, sort: '-created')).items;
    } catch (e) {
      if (mounted) toast(context, Api.errorText(e));
      return;
    }
    files = files.where((r) => _isMedia(r.getStringValue('file'))).toList();
    if (!mounted) return;
    if (files.isEmpty) {
      toast(context, 'В Winter Cloud нет видео и музыки.');
      return;
    }
    String name(RecordModel r) {
      final n = r.getStringValue('name').trim();
      return n.isNotEmpty ? n : prettyFileName(r.getStringValue('file'));
    }

    final picked = await _pickList(files.map((r) => (name(r), r.getStringValue('folder'))).toList());
    if (picked == null) return;
    final r = files[picked];
    await _send({'kind': 'file', 'src': {'c': 'cloud_files', 'r': r.id, 'f': r.getStringValue('file')}, 'title': name(r)});
  }

  Future<int?> _pickList(List<(String, String)> rows) => showModalBottomSheet<int>(
        context: context,
        isScrollControlled: true,
        builder: (c) => SafeArea(
          child: SizedBox(
            height: MediaQuery.of(c).size.height * 0.7,
            child: ListView(children: [
              for (final (i, r) in rows.indexed)
                ListTile(
                  leading: Icon(_audioExt.contains(_ext(r.$1)) ? Icons.music_note : Icons.movie_outlined),
                  title: Text(r.$1, maxLines: 2, overflow: TextOverflow.ellipsis),
                  subtitle: r.$2.isEmpty ? null : Text(r.$2, style: W.small),
                  onTap: () => Navigator.pop(c, i),
                ),
            ]),
          ),
        ),
      );

  void _fullscreen() => Navigator.of(context).push(MaterialPageRoute(
        builder: (c) => Scaffold(
          backgroundColor: Colors.black,
          body: GestureDetector(
            onTap: () => Navigator.pop(c),
            child: Center(child: Video(controller: controller, controls: NoVideoControls)),
          ),
        ),
      ));

  // ───────────── экран ─────────────

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: Text('🎬 Вместе · ${widget.title}', maxLines: 1, overflow: TextOverflow.ellipsis),
          actions: [
            if (room != null)
              IconButton(
                tooltip: 'Выключить для всех',
                icon: const Icon(Icons.stop_circle_outlined),
                onPressed: () async {
                  if (!await confirm(context, 'Выключить для всех?', 'Видео остановится у всех в чате.')) return;
                  try {
                    await _pb.send('/api/wc/watch/stop', method: 'POST', body: {'chat': widget.chatId});
                    _clear();
                  } catch (e) {
                    if (context.mounted) toast(context, Api.errorText(e));
                  }
                },
              ),
          ],
        ),
        body: SafeArea(child: _body()),
      );

  Widget _body() {
    if (loading) return const Center(child: CircularProgressIndicator());
    if (error != null) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Text(error!, style: W.body, textAlign: TextAlign.center),
            const SizedBox(height: 10),
            OutlinedButton(onPressed: _load, child: const Text('Повторить')),
          ]),
        ),
      );
    }
    final r = room;
    if (r == null) {
      return ListView(padding: const EdgeInsets.all(20), children: [
        const Center(child: Text('🍿', style: TextStyle(fontSize: 72))),
        Center(child: Text('Смотреть вместе', style: W.h1)),
        const SizedBox(height: 10),
        Text(
          'Видео и музыка играют у всех в чате одновременно: кто-то ставит паузу или перематывает — у остальных тоже. '
          'Удобно вместе с голосовой комнатой: смотрите и сразу обсуждаете.',
          style: W.body,
        ),
        const SizedBox(height: 8),
        Text(
          _desktop
              ? 'Можно: YouTube, видео и музыка из чата, файлы из Winter Cloud, прямые ссылки.'
              : 'Можно: видео и музыка из чата, файлы из Winter Cloud, прямые ссылки. YouTube на телефоне открывается в приложении YouTube.',
          style: W.small,
        ),
        const SizedBox(height: 20),
        SizedBox(
          height: 52,
          child: FilledButton.icon(onPressed: busy ? null : _choose, icon: const Icon(Icons.play_circle_outline), label: const Text('Выбрать, что смотреть')),
        ),
      ]);
    }

    final playing = r.getBoolValue('playing');
    final dur = player.state.duration;
    final posSec = _dragging ?? (_ready ? player.state.position.inMilliseconds / 1000 : _target);
    final durSec = dur.inMilliseconds / 1000;
    final actor = r.getStringValue('actor');

    return ListView(padding: const EdgeInsets.all(12), children: [
      ClipRRect(
        borderRadius: BorderRadius.circular(14),
        child: AspectRatio(
          aspectRatio: 16 / 9,
          child: Container(
            color: Colors.black,
            child: Stack(fit: StackFit.expand, children: [
              if (mediaError == null) Video(controller: controller, controls: NoVideoControls),
              if (mediaError == null && _ready && _audioOnly)
                Center(child: Icon(Icons.music_note, size: 72, color: W.ice.withValues(alpha: 0.7))),
              if (mediaError == null && !_ready)
                Center(
                  child: Column(mainAxisSize: MainAxisSize.min, children: [
                    const CircularProgressIndicator(),
                    if (status != null) ...[
                      const SizedBox(height: 10),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                        child: Text(status!, style: const TextStyle(color: Colors.white70), textAlign: TextAlign.center),
                      ),
                    ],
                  ]),
                ),
              if (mediaError == 'phone-youtube') _phoneYoutube(r),
              if (mediaError != null && mediaError != 'phone-youtube')
                Center(
                  child: Padding(
                    padding: const EdgeInsets.all(16),
                    child: Text(mediaError!, style: const TextStyle(color: Colors.white70), textAlign: TextAlign.center),
                  ),
                ),
              if (_ready && !_audioOnly)
                Positioned(
                  right: 6,
                  bottom: 6,
                  child: IconButton(onPressed: _fullscreen, icon: const Icon(Icons.fullscreen, color: Colors.white)),
                ),
            ]),
          ),
        ),
      ),
      const SizedBox(height: 10),
      Text(r.getStringValue('title').isEmpty ? 'Без названия' : r.getStringValue('title'), style: W.h2, maxLines: 2, overflow: TextOverflow.ellipsis),
      if (actor.isNotEmpty)
        Text('${playing ? '▶' : '⏸'} ${Api.I.nameOf(actor)} ${playing ? 'включил(а)' : 'поставил(а) на паузу'}', style: W.small),
      const SizedBox(height: 6),
      Row(children: [
        IconButton.filled(
          iconSize: 30,
          onPressed: busy ? null : _playPause,
          icon: Icon(playing ? Icons.pause : Icons.play_arrow),
        ),
        const SizedBox(width: 8),
        Expanded(
          child: Slider(
            value: durSec > 0 ? posSec.clamp(0, durSec).toDouble() : 0,
            max: durSec > 0 ? durSec : 1,
            onChanged: durSec > 0 ? (v) => setState(() => _dragging = v) : null,
            onChangeEnd: durSec > 0
                ? (v) {
                    _dragging = null;
                    _seekTo(v);
                  }
                : null,
          ),
        ),
        Text('${_clock(Duration(milliseconds: (posSec * 1000).round()))} / ${_clock(dur)}', style: W.small),
      ]),
      Row(children: [
        IconButton(onPressed: () => _seekTo((posSec - 10).clamp(0, durSec > 0 ? durSec : 1e9).toDouble()), icon: const Icon(Icons.replay_10)),
        IconButton(onPressed: () => _seekTo((posSec + 10).clamp(0, durSec > 0 ? durSec : 1e9).toDouble()), icon: const Icon(Icons.forward_10)),
        const Spacer(),
        Icon(Icons.volume_up, size: 18, color: W.muted),
        SizedBox(
          width: 120,
          child: Slider(value: player.state.volume.clamp(0, 100).toDouble(), max: 100, onChanged: (v) => player.setVolume(v)),
        ),
      ]),
      Text('Громкость — только у тебя. Пауза и перемотка — у всех.', style: W.small),
      const SizedBox(height: 14),
      OutlinedButton.icon(onPressed: busy ? null : _choose, icon: const Icon(Icons.swap_horiz), label: const Text('Включить другое')),
    ]);
  }

  Widget _phoneYoutube(RecordModel r) {
    final src = Map<String, dynamic>.from(r.data['src'] as Map? ?? const {});
    final id = '${src['id'] ?? youtubeId('${src['url']}') ?? ''}';
    final t = _target.floor();
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          const Icon(Icons.smart_display, color: Colors.redAccent, size: 48),
          const SizedBox(height: 6),
          const Text('На телефоне YouTube играет в своём приложении', style: TextStyle(color: Colors.white), textAlign: TextAlign.center),
          const SizedBox(height: 10),
          FilledButton.icon(
            onPressed: () => openUrl(context, Uri.parse('https://www.youtube.com/watch?v=$id&t=${t}s')),
            icon: const Icon(Icons.open_in_new),
            label: Text('Открыть с ${_clock(Duration(seconds: t))}'),
          ),
        ]),
      ),
    );
  }
}

/// yt-dlp на ПК: скачивается один раз (≈18 МБ) и достаёт из ссылки YouTube адреса видео и звука.
class _Ytdlp {
  static Future<File> _exe() async {
    final dir = await getApplicationSupportDirectory();
    return File('${dir.path}${Platform.pathSeparator}${Platform.isWindows ? 'yt-dlp.exe' : 'yt-dlp'}');
  }

  static final Map<String, (DateTime, List<String>)> _cache = {};

  static Future<void> _download(File f, void Function(String) status) async {
    final asset = Platform.isWindows ? 'yt-dlp.exe' : 'yt-dlp_linux';
    final req = http.Request('GET', Uri.parse('https://github.com/yt-dlp/yt-dlp/releases/latest/download/$asset'));
    final res = await http.Client().send(req).timeout(const Duration(seconds: 30));
    if (res.statusCode != 200) throw 'не скачался помощник для YouTube (${res.statusCode})';
    final total = res.contentLength ?? 0;
    final tmp = File('${f.path}.part');
    final sink = tmp.openWrite();
    var got = 0;
    await for (final chunk in res.stream) {
      sink.add(chunk);
      got += chunk.length;
      if (total > 0) status('Скачиваю помощник для YouTube (один раз): ${got * 100 ~/ total}%');
    }
    await sink.close();
    if (await f.exists()) await f.delete();
    await tmp.rename(f.path);
    if (!Platform.isWindows) await Process.run('chmod', ['+x', f.path]);
  }

  static Future<List<String>> _run(File exe, String url) async {
    final res = await Process.run(exe.path, [
      '--no-playlist',
      '--no-warnings',
      '-f',
      'bv*[height<=720][vcodec^=avc1]+ba[ext=m4a]/b[height<=720]/b',
      '--print',
      'urls',
      url,
    ]).timeout(const Duration(seconds: 60));
    final urls = '${res.stdout}'.split('\n').map((l) => l.trim()).where((l) => l.startsWith('http')).toList();
    if (urls.isEmpty) {
      final err = '${res.stderr}'.trim().split('\n').where((l) => l.isNotEmpty).lastOrNull ?? 'нет ответа';
      throw err;
    }
    return urls;
  }

  /// Адреса: [видео] или [видео, звук]. Ссылки YouTube живут несколько часов — держим 2 часа.
  static Future<List<String>> resolve(String url, void Function(String) status) async {
    final c = _cache[url];
    if (c != null && DateTime.now().difference(c.$1).inMinutes < 120) return c.$2;
    final exe = await _exe();
    if (!await exe.exists()) await _download(exe, status);
    status('Открываю YouTube…');
    List<String> urls;
    try {
      urls = await _run(exe, url);
    } catch (_) {
      // YouTube часто меняется — обновляем yt-dlp и пробуем ещё раз.
      status('Обновляю помощник для YouTube…');
      try {
        await Process.run(exe.path, ['-U']).timeout(const Duration(seconds: 90));
      } catch (_) {
        await _download(exe, status);
      }
      urls = await _run(exe, url);
    }
    _cache[url] = (DateTime.now(), urls);
    return urls;
  }
}
