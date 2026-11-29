import 'package:flutter/material.dart';

import '../api.dart';
import '../theme.dart';
import 'party_base.dart';

const _optionColors = [Color(0xFF1E88E5), Color(0xFFE53935), Color(0xFF43A047), Color(0xFFFB8C00)];

/// Викторина в группе: 10 вопросов про Доту и игры, 15 секунд на ответ, очки за скорость.
class QuizScreen extends StatefulWidget {
  const QuizScreen({super.key, required this.chatId, required this.title});
  final String chatId;
  final String title;

  @override
  State<QuizScreen> createState() => _QuizScreenState();
}

class _QuizScreenState extends State<QuizScreen> with PartyGame<QuizScreen> {
  @override
  String get collection => 'quiz_games';
  @override
  String get prefix => '/api/wc/quiz';
  @override
  String get chatId => widget.chatId;

  String cat = 'mix';
  int? myPick;
  int _pickRound = -1;

  @override
  void initState() {
    super.initState();
    startParty();
  }

  @override
  void dispose() {
    stopParty();
    super.dispose();
  }

  Map<String, dynamic> get q => Map<String, dynamic>.from(game?.data['q'] as Map? ?? const {});
  Map<String, dynamic> get last => Map<String, dynamic>.from(game?.data['last'] as Map? ?? const {});

  Future<void> _answer(int i) async {
    final round = game!.getIntValue('round');
    if (_pickRound == round) return;
    setState(() {
      myPick = i;
      _pickRound = round;
    });
    await call('answer', extra: {'index': i}, quiet: true);
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(
          title: Text('🧠 Викторина · ${widget.title}', maxLines: 1, overflow: TextOverflow.ellipsis),
          actions: [
            if (game != null && isHost)
              PopupMenuButton<String>(
                onSelected: (v) => call('close'),
                itemBuilder: (_) => const [PopupMenuItem(value: 'close', child: Text('Закрыть игру'))],
              ),
          ],
        ),
        body: SafeArea(child: _body()),
      );

  Widget _body() {
    if (loading) return const Center(child: CircularProgressIndicator());
    if (error != null) return errorView();
    if (game == null) {
      return ListView(padding: const EdgeInsets.all(20), children: [
        const Center(child: Text('🧠', style: TextStyle(fontSize: 72))),
        Center(child: Text('Викторина', style: W.h1)),
        const SizedBox(height: 10),
        Text('10 вопросов про Доту и игры, 15 секунд на ответ. Правильно и быстро — больше очков.', style: W.body),
        const SizedBox(height: 20),
        FilledButton.icon(onPressed: busy ? null : create, icon: const Icon(Icons.group_add), label: const Text('Создать и позвать группу')),
      ]);
    }
    return switch (status) {
      'lobby' => _lobby(),
      'question' || 'reveal' => _question(),
      _ => _results(),
    };
  }

  Widget _catPicker() => Wrap(spacing: 8, runSpacing: 8, children: [
        for (final (code, label) in const [('mix', 'Всё подряд'), ('dota', 'Dota 2'), ('games', 'Игры')])
          ChoiceChip(label: Text(label), selected: cat == code, onSelected: (_) => setState(() => cat = code)),
      ]);

  Widget _lobby() => ListView(padding: const EdgeInsets.all(16), children: [
        Text('Ждём игроков', style: W.h1),
        const SizedBox(height: 4),
        Text('Можно играть и одному — на рекорд.', style: W.small),
        const SizedBox(height: 12),
        playerChips(),
        const SizedBox(height: 16),
        lobbyControls(startLabel: 'Поехали!', minPlayers: 1, hostOptions: _catPicker(), startExtra: {'cat': cat}),
        const SizedBox(height: 12),
        scoreTable(title: 'Прошлая игра'),
      ]);

  Widget _question() {
    final round = game!.getIntValue('round');
    if (_pickRound != round && status == 'question') myPick = null;
    final options = [for (final o in (q['options'] as List? ?? const [])) '$o'];
    final reveal = status == 'reveal';
    final correct = (last['correct'] as num?)?.toInt();
    final right = {for (final r in (last['right'] as List? ?? const [])) '$r'};
    final answered = {for (final a in (game!.data['answered'] as List? ?? const [])) '$a'};
    return ListView(padding: const EdgeInsets.all(16), children: [
      Row(children: [
        Text('Вопрос ${q['n'] ?? round} из ${q['total'] ?? 10}', style: W.small),
        const Spacer(),
        Text(q['cat'] == 'dota' ? 'Dota 2' : 'Игры', style: W.small),
      ]),
      const SizedBox(height: 6),
      if (!reveal) timerBar(15000) else const SizedBox(height: 22),
      const SizedBox(height: 10),
      Text('${q['q'] ?? ''}', style: W.h1.copyWith(fontSize: 22)),
      const SizedBox(height: 18),
      for (final (i, o) in options.indexed)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: SizedBox(
            height: 58,
            child: FilledButton(
              style: FilledButton.styleFrom(
                backgroundColor: reveal
                    ? (i == correct ? W.good : (i == myPick ? W.bad : W.surface2))
                    : (myPick == null ? _optionColors[i % 4] : (i == myPick ? _optionColors[i % 4] : W.surface2)),
                foregroundColor: Colors.white,
                alignment: Alignment.centerLeft,
              ),
              onPressed: !reveal && myPick == null && inGame ? () => _answer(i) : () {},
              child: Text(o, style: const TextStyle(fontSize: 17, fontWeight: FontWeight.w700)),
            ),
          ),
        ),
      const SizedBox(height: 6),
      if (!reveal)
        Text(myPick == null ? (inGame ? 'Выбирай!' : 'Ты смотришь — присоединишься в следующей игре.') : 'Ответ принят. Ждём остальных…',
            style: W.body)
      else
        Text(right.isEmpty ? 'Никто не угадал 😅' : 'Верно: ${right.map(Api.I.nameOf).join(', ')}', style: W.body.copyWith(color: W.good)),
      const SizedBox(height: 10),
      playerChips(marked: reveal ? right : answered),
      const SizedBox(height: 12),
      scoreTable(),
    ]);
  }

  Widget _results() => ListView(padding: const EdgeInsets.all(16), children: [
        const Center(child: Text('🏆', style: TextStyle(fontSize: 64))),
        Center(child: Text('Итоги', style: W.h1)),
        const SizedBox(height: 12),
        scoreTable(),
        const SizedBox(height: 12),
        if (isHost) ...[
          _catPicker(),
          const SizedBox(height: 10),
          FilledButton.icon(onPressed: busy ? null : () => call('start', extra: {'cat': cat}), icon: const Icon(Icons.replay), label: const Text('Ещё раз')),
        ] else if (!inGame)
          FilledButton.icon(onPressed: busy ? null : () => call('join'), icon: const Icon(Icons.login), label: const Text('Играю!')),
        if (inGame) TextButton(onPressed: busy ? null : () => call('leave'), child: const Text('Выйти из игры')),
      ]);
}
