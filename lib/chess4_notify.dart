import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_local_notifications/flutter_local_notifications.dart';
import 'package:http/http.dart' as http;
import 'package:shared_preferences/shared_preferences.dart';

import 'night_remind.dart';
import 'settings.dart';

/// «Твой ход» в шахматах на четверых (партии по сети из КБЖУ Трекера).
///
/// Пока Winter Chat запущен (на ПК — в трее, на Android — со службой «на связи»), раз в 20 секунд
/// спрашиваем сервер, где сейчас мой ход. Если я и так смотрю на доску в КБЖУ — молчим
/// (сервер знает, кто сейчас открыл партию). Закрытое приложение проверяет раз в ~15 минут (bg_notify.dart).
class Chess4Notify {
  static const kDone = 'chess4_notified';
  static final _n = FlutterLocalNotificationsPlugin();
  static Timer? _t;
  static bool _busy = false;

  static void start() {
    if (!NightRemind.supported) return;
    _t ??= Timer.periodic(const Duration(seconds: 20), (_) => check());
    check();
  }

  static String _clock(int ms) {
    final s = (ms / 1000).ceil().clamp(0, 99999);
    return '${s ~/ 60}:${(s % 60).toString().padLeft(2, '0')}';
  }

  /// Где мой ход и об этом ещё не напоминали (проверяется тестами).
  static List<({String key, String title, String body})> due(List<Map> items, String myId, Set<String> done, int now) {
    final out = <({String key, String title, String body})>[];
    for (final g in items) {
      if (g['status'] != 'playing') continue;
      final st = (g['state'] as Map?) ?? const {};
      final seats = (g['seats'] as List? ?? const []).whereType<Map>().toList();
      final turn = (st['turn'] as num?)?.toInt() ?? -1;
      if (turn < 0 || turn >= seats.length || '${seats[turn]['u'] ?? ''}' != myId) continue;
      if ((g['watching'] as List? ?? const []).contains(myId)) continue;
      final key = '${g['id']}:${g['seq']}';
      if (done.contains(key)) continue;
      final turnAt = (st['turnAt'] as num?)?.toInt() ?? 0;
      if (turnAt > 0 && now - turnAt < 4000) continue; // только что — может, сам сейчас ходит
      final others = [for (final s in seats) if ('${s['u'] ?? ''}'.isNotEmpty && '${s['u']}' != myId) '${s['name']}'];
      final moves = (st['moves'] as List? ?? const []).length;
      final clocks = st['clocks'];
      var left = '';
      if (clocks is List && clocks.length == 4) {
        final ms = (clocks[turn] as num).toInt() - (turnAt > 0 ? now - turnAt : 0);
        left = ' · у тебя ${_clock(ms)}';
      }
      final tourn = '${g['tournament'] ?? ''}'.isNotEmpty ? ' · турнир, раунд ${((g['round'] as num?)?.toInt() ?? 0) + 1}' : '';
      out.add((
        key: key,
        title: '♟ Твой ход в шахматах на четверых',
        body: '${others.isEmpty ? 'С ботами' : 'С ${others.join(', ')}'} · ход ${moves + 1}$left$tourn. Открой КБЖУ Трекер.',
      ));
    }
    return out;
  }

  static Future<void> check({bool background = false}) async {
    if (_busy) return;
    _busy = true;
    try {
      final p = await SharedPreferences.getInstance();
      await p.reload();
      if (!(p.getBool(Settings.kNotify) ?? true) || Settings.dndActive(p)) return;
      final server = p.getString('server') ?? '';
      final auth = p.getString('auth');
      if (server.isEmpty || auth == null) return;
      final a = jsonDecode(auth) as Map;
      final token = '${a['token'] ?? ''}';
      final myId = '${(a['record'] as Map?)?['id'] ?? (a['model'] as Map?)?['id'] ?? ''}';
      if (token.isEmpty || myId.isEmpty) return;
      final r = await http.get(Uri.parse('$server/api/wc/chess4/list'), headers: {'Authorization': token}).timeout(const Duration(seconds: 15));
      if (r.statusCode != 200) return; // старый сервер — шахмат по сети нет
      final j = jsonDecode(utf8.decode(r.bodyBytes)) as Map;
      final items = (j['items'] as List? ?? const []).whereType<Map>().toList();
      final now = (j['now'] as num?)?.toInt() ?? DateTime.now().millisecondsSinceEpoch;
      final done = (p.getStringList(kDone) ?? const []).toSet();
      final list = due(items, myId, done, now);
      if (list.isEmpty) return;
      if (background) {
        await _n.initialize(const InitializationSettings(android: AndroidInitializationSettings('@mipmap/ic_launcher')));
      }
      final details = NotificationDetails(
        android: (p.getBool(Settings.kNotifySound) ?? true)
            ? const AndroidNotificationDetails('chess4', 'Шахматы: твой ход', importance: Importance.high, priority: Priority.high)
            : const AndroidNotificationDetails('chess4_silent', 'Шахматы: твой ход (без звука)', playSound: false, enableVibration: false),
        linux: const LinuxNotificationDetails(),
        windows: const WindowsNotificationDetails(),
      );
      for (final n in list) {
        await _n.show(7600 + (n.key.split(':').first.hashCode & 0x3ff), n.title, n.body, details);
        done.add(n.key);
      }
      await p.setStringList(kDone, done.toList().reversed.take(60).toList());
    } catch (e) {
      debugPrint('chess4 notify: $e');
    } finally {
      _busy = false;
    }
  }
}
