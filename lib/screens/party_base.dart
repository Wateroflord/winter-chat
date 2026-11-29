import 'dart:async';

import 'package:flutter/material.dart';
import 'package:pocketbase/pocketbase.dart';

import '../api.dart';
import '../theme.dart';
import '../widgets/avatar.dart';

/// Общее для пати-игр в группе («Рисуй и угадывай», викторина): запись игры на сервере,
/// обновления в реальном времени, действия через /api/wc/<игра>/<действие>, таймер раунда.
mixin PartyGame<T extends StatefulWidget> on State<T> {
  String get collection; // draw_games
  String get prefix; // /api/wc/draw
  String get chatId;

  PocketBase get pb => Api.I.pb;
  String get me => Api.I.myId;

  RecordModel? game;
  bool loading = true, busy = false;
  String? error;
  UnsubscribeFunc? _unsub;
  Timer? _clock;
  String _tickedFor = '';

  String get status => game?.getStringValue('status') ?? '';
  List<String> get players => game?.getListValue<String>('players') ?? const [];
  bool get isHost => game?.getStringValue('host') == me;
  bool get inGame => players.contains(me);
  int get msLeft => (game?.getIntValue('ends') ?? 0) - DateTime.now().millisecondsSinceEpoch;

  Map<String, int> get scores {
    final raw = game?.data['scores'];
    if (raw is! Map) return {};
    return {for (final e in raw.entries) '${e.key}': (e.value as num?)?.toInt() ?? 0};
  }

  /// Новое состояние игры пришло — экран может что-то догрузить (например, тайное слово).
  void onGameChanged(RecordModel? old) {}

  void startParty() {
    _load();
    _live();
    _clock = Timer.periodic(const Duration(milliseconds: 500), (_) {
      if (!mounted || game == null) return;
      final ends = game!.getIntValue('ends');
      final key = '${game!.getStringValue('status')}:${game!.getIntValue('round')}';
      if (ends > 0 && msLeft <= 0 && _tickedFor != key) {
        _tickedFor = key;
        unawaited(call('tick', quiet: true));
      }
      setState(() {});
    });
  }

  void stopParty() {
    _clock?.cancel();
    final u = _unsub;
    if (u != null) unawaited(u().catchError((_) {}));
  }

  void _setGame(RecordModel? r) {
    final old = game;
    game = r;
    onGameChanged(old);
    if (mounted) setState(() {});
  }

  Future<void> _live() async {
    try {
      _unsub = await pb.collection(collection).subscribe('*', (e) {
        final r = e.record;
        if (r == null || r.getStringValue('chat') != chatId) return;
        _setGame(e.action == 'delete' ? null : r);
      });
    } catch (_) {}
  }

  Future<void> _load() async {
    try {
      final list = await pb.collection(collection).getList(perPage: 1, filter: 'chat = "$chatId"');
      error = null;
      _setGame(list.items.isEmpty ? null : list.items.first);
    } on ClientException catch (e) {
      error = e.statusCode == 404 ? 'На сервере нет этой игры — обнови Winter Chat Server через Winter Hub.' : Api.errorText(e);
    } catch (e) {
      error = Api.errorText(e);
    }
    if (mounted) setState(() => loading = false);
  }

  Future<void> reload() => _load();

  Future<bool> call(String action, {Map<String, dynamic> extra = const {}, bool quiet = false}) async {
    final g = game;
    if (g == null) return false;
    if (!quiet) setState(() => busy = true);
    var ok = true;
    try {
      await pb.send('$prefix/$action', method: 'POST', body: {'game': g.id, ...extra});
      if (!quiet) {
        final fresh = await pb.collection(collection).getOne(g.id).catchError((_) => g);
        _setGame(fresh);
      }
    } catch (e) {
      ok = false;
      if (e is ClientException && e.statusCode == 404) {
        _setGame(null);
      } else if (!quiet && mounted) {
        toast(context, Api.errorText(e));
      }
    }
    if (mounted && !quiet) setState(() => busy = false);
    return ok;
  }

  Future<void> create() async {
    setState(() => busy = true);
    try {
      await pb.send('$prefix/create', method: 'POST', body: {'chat': chatId});
      await _load();
    } on ClientException catch (e) {
      if (mounted) toast(context, e.statusCode == 404 ? 'Обнови Winter Chat Server через Winter Hub.' : Api.errorText(e));
    } catch (e) {
      if (mounted) toast(context, Api.errorText(e));
    }
    if (mounted) setState(() => busy = false);
  }

  // ───── общие куски экрана ─────

  Widget errorView() => Center(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Text(error!, style: W.body, textAlign: TextAlign.center),
            const SizedBox(height: 10),
            OutlinedButton(onPressed: reload, child: const Text('Повторить')),
          ]),
        ),
      );

  Widget playerChips({Set<String> marked = const {}, String? special, String specialLabel = ''}) => Wrap(
        spacing: 8,
        runSpacing: 8,
        children: [
          for (final p in players)
            Chip(
              avatar: UserAvatar(p, size: 24),
              label: Text([
                p == me ? '${Api.I.nameOf(p)} (ты)' : Api.I.nameOf(p),
                if (p == special) specialLabel,
                if (marked.contains(p)) '✓',
              ].where((s) => s.isNotEmpty).join(' ')),
              backgroundColor: marked.contains(p) ? W.good.withValues(alpha: 0.18) : null,
            ),
        ],
      );

  Widget lobbyControls({String startLabel = 'Начать', int minPlayers = 2, Widget? hostOptions, Map<String, dynamic> startExtra = const {}}) {
    final enough = players.length >= minPlayers;
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      if (!inGame)
        FilledButton.icon(onPressed: busy ? null : () => call('join'), icon: const Icon(Icons.login), label: const Text('Играю!')),
      if (inGame && isHost) ...[
        if (hostOptions != null) hostOptions,
        const SizedBox(height: 10),
        FilledButton.icon(
          onPressed: busy || !enough ? null : () => call('start', extra: startExtra),
          icon: const Icon(Icons.play_arrow),
          label: Text(enough ? startLabel : 'Нужно ещё ${minPlayers - players.length}'),
        ),
      ],
      if (inGame && !isHost) Center(child: Text('Начнёт ${Api.I.nameOf(game!.getStringValue('host'))}', style: W.small)),
      if (inGame) TextButton(onPressed: busy ? null : () => call('leave'), child: const Text('Выйти из игры')),
    ]);
  }

  Widget scoreTable({String title = 'Счёт'}) {
    final rows = scores.entries.toList()..sort((a, b) => b.value.compareTo(a.value));
    if (rows.isEmpty) return const SizedBox.shrink();
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title, style: W.h2),
          const SizedBox(height: 6),
          for (final (i, r) in rows.indexed)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: Row(children: [
                SizedBox(width: 28, child: Text(i == 0 ? '👑' : '${i + 1}.', style: W.body)),
                UserAvatar(r.key, size: 26),
                const SizedBox(width: 8),
                Expanded(child: Text(Api.I.nameOf(r.key), style: W.body)),
                Text('${r.value}', style: W.h2),
              ]),
            ),
        ]),
      ),
    );
  }

  Widget timerBar(int totalMs, {Color? color}) {
    final left = msLeft.clamp(0, totalMs);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      LinearProgressIndicator(value: totalMs == 0 ? 0 : left / totalMs, minHeight: 6, color: color ?? (left < 5000 ? W.warn : W.ice)),
      const SizedBox(height: 2),
      Text('${(left / 1000).ceil()} с', style: W.small, textAlign: TextAlign.right),
    ]);
  }
}
